package userstore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// The sealed form (USR-SEA-1 to USR-SEA-9). docs/design/user-store-encryption.md has the exact bytes.

// KeySize is the number of bytes of the key of the application and of the data key.
const KeySize = 32

// mostSeals is the number of seals that one data key can make (USR-SEA-4).
const mostSeals = 1 << 32

const nonceSize = 12

// sealSchema has the wrapped data key and the number of its seals. Only a sealed store has it.
const sealSchema = `CREATE TABLE seal (one INTEGER PRIMARY KEY CHECK (one = 1), wrapped BLOB NOT NULL, seals INTEGER NOT NULL)`

// sealedType is in the type column of a sealed content. The type itself is in the sealed bytes.
var sealedType = []byte(sealed)

// dataKey is a data key that the key of the application opened, with its wrapped form.
type dataKey struct {
	wrapped []byte
	aead    cipher.AEAD
	key     []byte
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func random(size int) []byte {
	b := make([]byte, size)
	_, _ = rand.Read(b) // it never gives an error
	return b
}

// fields joins byte sequences. The length before each one makes two different lists different.
func fields(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(binary.BigEndian.AppendUint32(out, uint32(len(p))), p...)
	}
	return out
}

func decimal(n int64) []byte { return strconv.AppendInt(nil, n, 10) }

func wrapAAD(h user.Head) []byte {
	return fields([]byte("aavanam-user-wrap/v1"), []byte(h.StoreID), decimal(h.Generation.Number), []byte(h.Generation.ID))
}

// wrap protects a data key with the key of the application.
func wrap(key, data []byte, h user.Head) (*dataKey, error) {
	outer, err := gcm(key)
	if err != nil {
		return nil, err
	}
	aead, err := gcm(data)
	if err != nil {
		return nil, err
	}
	nonce := random(nonceSize)
	return &dataKey{wrapped: outer.Seal(nonce, nonce, data, wrapAAD(h)), aead: aead, key: data}, nil
}

func unwrap(key, wrapped []byte, h user.Head) (*dataKey, error) {
	outer, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(wrapped) != nonceSize+KeySize+outer.Overhead() {
		return nil, fmt.Errorf("%w: the wrapped data key has %d bytes", ErrKey, len(wrapped))
	}
	data, err := outer.Open(nil, wrapped[:nonceSize], wrapped[nonceSize:], wrapAAD(h))
	if err != nil {
		return nil, fmt.Errorf("%w: it does not open the data key of the store", ErrKey)
	}
	aead, err := gcm(data)
	if err != nil {
		return nil, err
	}
	return &dataKey{wrapped: slices.Clone(wrapped), aead: aead, key: data}, nil
}

// place names one content of a store: the part, the key of its row, the number of the row and its links.
type place struct {
	part, name string
	number     []byte
	links      jsontext.Value
}

func (p place) aad(storeID string) []byte {
	return fields([]byte("aavanam-user-seal/v1"), []byte(storeID), []byte(p.part), []byte(p.name), p.number, canon.Canonical(p.links))
}

func revisionPlace(r user.Revision) place {
	return place{"revision", r.Key, decimal(r.Number), jsontext.O(jsontext.M("request", jsontext.S(r.Request)), jsontext.M("sources", sourceSet(r.Sources)))}
}

func intentPlace(key string, number int64, i user.Intent) place {
	affects := make([]jsontext.Value, len(i.Affects))
	for n, a := range i.Affects {
		affects[n] = jsontext.S(a)
	}
	return place{"intent", key, decimal(number), jsontext.O(jsontext.M("affects", set(affects)), jsontext.M("sources", sourceSet(i.Sources)))}
}

func receiptPlace(key string, number int64, x user.Receipt) place {
	at := place{part: "receipt", name: key, links: jsontext.O(
		jsontext.M("erases", changeList(x.Erases)),
		jsontext.M("generation", generationValue(x.Generation)),
		jsontext.M("sequence", jsontext.N(float64(x.Sequence))),
		jsontext.M("sources", sourceSet(x.Sources)),
		jsontext.M("writes", changeList(x.Writes)))}
	if number != 0 { // a request with no intent has no number
		at.number = decimal(number)
	}
	return at
}

// set gives the entries of a set in the order of their canonical bytes.
func set(list []jsontext.Value) jsontext.Value {
	slices.SortFunc(list, func(a, b jsontext.Value) int { return bytes.Compare(canon.Canonical(a), canon.Canonical(b)) })
	return jsontext.A(list)
}

func sourceValues(list []user.Source) []jsontext.Value {
	out := make([]jsontext.Value, len(list))
	for i, s := range list {
		if s.Request != "" {
			out[i] = jsontext.O(jsontext.M("request", jsontext.S(s.Request)))
		} else {
			out[i] = jsontext.O(jsontext.M("key", jsontext.S(s.Key)), jsontext.M("revision", jsontext.N(float64(s.Revision))))
		}
	}
	return out
}

func generationValue(g user.Generation) jsontext.Value {
	return jsontext.O(jsontext.M("number", jsontext.N(float64(g.Number))), jsontext.M("id", jsontext.S(g.ID)))
}

func sourceSet(list []user.Source) jsontext.Value { return set(sourceValues(list)) }

// changeList keeps the order of the receipt.
func changeList(list []user.Change) jsontext.Value {
	out := make([]jsontext.Value, len(list))
	for i, c := range list {
		out[i] = jsontext.O(jsontext.M("key", jsontext.S(c.Key)), jsontext.M("revision", jsontext.N(float64(c.Revision))))
	}
	return jsontext.A(out)
}

// seal gives the nonce, the encrypted type and body, and the tag.
func (d *dataKey) seal(nonce []byte, aad []byte, kind string, body []byte) []byte {
	plain := append(fields([]byte(kind)), body...)
	return d.aead.Seal(slices.Clone(nonce), nonce, plain, aad)
}

var errContent = errors.New("the check of a sealed content failed")

func (d *dataKey) open(content, aad []byte) (kind string, body []byte, err error) {
	if len(content) < nonceSize {
		return "", nil, errContent
	}
	plain, err := d.aead.Open(nil, content[:nonceSize], content[nonceSize:], aad)
	if err != nil || len(plain) < 4 {
		return "", nil, errContent
	}
	size := uint64(binary.BigEndian.Uint32(plain))
	if size > uint64(len(plain)-4) {
		return "", nil, errContent
	}
	return string(plain[4 : 4+size]), plain[4+size:], nil
}

// stored gives the two columns of a content. Each write of content calls it, and each read calls loaded.
func (t *tx) stored(at place, kind string, body []byte) (kindColumn, bodyColumn []byte) {
	if t.file.key == nil {
		if body == nil {
			body = []byte{} // not NULL
		}
		return []byte(kind), body
	}
	if !t.Seals(1) {
		ops.Raise(errors.New("the data key cannot make one more seal")) // the operation checks this before (USR-SEA-4)
	}
	t.exec(`UPDATE seal SET seals = seals + 1`)
	return sealedType, t.data.seal(random(nonceSize), at.aad(t.head.StoreID), kind, body)
}

// loaded gives the type and the body of a content, or a fault with no byte of it (USR-SEA-6).
func (t *tx) loaded(at place, kindColumn, bodyColumn []byte) (kind string, body []byte) {
	if t.file.key == nil {
		return string(kindColumn), bodyColumn
	}
	kind, body, err := t.data.open(bodyColumn, at.aad(t.head.StoreID))
	raise(err)
	return kind, body
}

// unlock gets the data key for the transaction. A different process can have changed the key of the application.
func (t *tx) unlock() error {
	var wrapped []byte
	if err := t.conn.QueryRowContext(t.ctx, `SELECT wrapped FROM seal`).Scan(&wrapped); err != nil {
		return err
	}
	if d := t.file.data.Load(); d != nil && bytes.Equal(d.wrapped, wrapped) {
		t.data = d
		return nil
	}
	d, err := unwrap(t.file.key, wrapped, t.head)
	if err != nil {
		return err
	}
	t.data = d
	return nil
}

// renew makes a new data key for the new identity of a store: at the create and at a restore (USR-SEA-3). The store has
// no content then.
func (t *tx) renew() {
	d, err := wrap(t.file.key, random(KeySize), t.head)
	raise(err)
	t.exec(`DELETE FROM seal`)
	t.exec(`INSERT INTO seal (one, wrapped, seals) VALUES (1, ?, 0)`, d.wrapped)
	t.data = d
}

// Seals tells if the store can make `count` more seals (USR-SEA-4). A plain store makes no seal.
func (t *tx) Seals(count int64) bool {
	if t.file.key == nil {
		return true
	}
	var made int64
	raise(t.conn.QueryRowContext(t.ctx, `SELECT seals FROM seal`).Scan(&made))
	return made+count <= mostSeals
}
