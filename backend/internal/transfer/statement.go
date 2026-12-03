package transfer

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"sort"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/kinds"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/internal/filter"
	"github.com/mohanraj00/aavanam/backend/internal/write"
)

// The signed root statement of a bundle and the trust state of a device store (document 26).

const (
	statementFormat = "aavanam-root-statement/v1" // SGN-STM-1
	keysFormat      = "aavanam-statement-keys/v1" // SGN-KEY-4
	maxVersion      = 1<<53 - 1                   // the highest version of a key set (SGN-KEY-4)
)

var (
	fieldPrime = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	// curveD is the constant d of the curve -x^2 + y^2 = 1 + d x^2 y^2: -121665/121666.
	curveD = func() *big.Int {
		d := new(big.Int).ModInverse(big.NewInt(121666), fieldPrime)
		return d.Mod(d.Mul(d, big.NewInt(-121665)), fieldPrime)
	}()
	// smallOrder has the encoding of each of the 8 points of small order (SGN-SIG-3, condition 2). A test
	// of the reference store finds the same 8 encodings with `[8]A`.
	smallOrder = func() map[[32]byte]bool {
		out := map[[32]byte]bool{}
		for _, text := range []string{
			"0100000000000000000000000000000000000000000000000000000000000000",
			"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			"0000000000000000000000000000000000000000000000000000000000000000",
			"0000000000000000000000000000000000000000000000000000000000000080",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
			"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
		} {
			data, _ := hex.DecodeString(text)
			out[[32]byte(data)] = true
		}
		return out
	}()
)

// ValidPublicKey tells if 32 bytes are a valid public key (SGN-SIG-3): they decode to a point by RFC 8032,
// section 5.1.3, and the point is not a point of small order. The package crypto/ed25519 also accepts an
// encoding with `y` not less than `p`, so this check comes before each use of a key.
func ValidPublicKey(key []byte) bool {
	if len(key) != 32 || smallOrder[[32]byte(key)] {
		return false
	}
	big32 := make([]byte, 32) // the bytes are little-endian, and the highest bit is the sign of x
	for i, b := range key {
		big32[31-i] = b
	}
	sign := big32[0] >> 7
	big32[0] &= 0x7f
	y := new(big.Int).SetBytes(big32)
	if y.Cmp(fieldPrime) >= 0 {
		return false
	}
	y2 := new(big.Int).Mul(y, y)
	u := new(big.Int).Sub(y2, big.NewInt(1))
	v := new(big.Int).Mul(y2, curveD)
	v.Add(v, big.NewInt(1)).Mod(v, fieldPrime)
	if v.Sign() == 0 || v.ModInverse(v, fieldPrime) == nil {
		return false
	}
	x2 := u.Mul(u, v).Mod(u, fieldPrime)
	x := new(big.Int).ModSqrt(x2, fieldPrime)
	if x == nil {
		return false // no point of the curve has this y
	}
	return !(x.Sign() == 0 && sign == 1)
}

// coded returns the bytes of a value that is the base64 encoding of `size` bytes. The text is the encoding
// of its bytes, so a text with a different padding or with unused bits that are not 0 gives false.
func coded(v jsontext.Value, size int) ([]byte, bool) {
	if v.Kind != jsontext.String {
		return nil, false
	}
	data, err := base64.StdEncoding.DecodeString(v.Str)
	if err != nil || len(data) != size || base64.StdEncoding.EncodeToString(data) != v.Str {
		return nil, false
	}
	return data, true
}

func isPublicKey(v jsontext.Value) bool {
	data, ok := coded(v, 32)
	return ok && ValidPublicKey(data)
}

func isSignature(v jsontext.Value) bool {
	_, ok := coded(v, 64)
	return ok
}

var isKeyID = ops.IsName(128) // SGN-KEY-1

// isTime tells if the value is a UTC time in the form `YYYY-MM-DDTHH:MM:SSZ`: a valid date and time, with
// a year from 0001 and a second from 00 to 59 (SGN-STM-1).
func isTime(v jsontext.Value) bool {
	const form = "0000-00-00T00:00:00Z"
	s := v.Str
	if v.Kind != jsontext.String || len(s) != len(form) {
		return false
	}
	var parts [6]int
	part := 0
	for i := 0; i < len(form); i++ {
		switch {
		case form[i] != '0':
			if s[i] != form[i] {
				return false
			}
			part++
		case s[i] < '0' || s[i] > '9':
			return false
		default:
			parts[part] = parts[part]*10 + int(s[i]-'0')
		}
	}
	year, month, day, hour, minute, second := parts[0], parts[1], parts[2], parts[3], parts[4], parts[5]
	if year < 1 || month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 {
		return false
	}
	// A day that the month does not have moves the date to the next month.
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Day() == day
}

// only tells if the object has each required key, and no key that is not required or optional.
func only(v jsontext.Value, required, optional []string) bool {
	if v.Kind != jsontext.Object {
		return false
	}
	for _, mem := range v.Obj {
		if !contains(required, mem.Key) && !contains(optional, mem.Key) {
			return false
		}
	}
	for _, name := range required {
		if !v.Has(name) {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isDigests(v jsontext.Value) bool { return ops.IsRefs(v) && !ops.HasDuplicate(v.Arr) }

// isStatement checks the form of a statement (SGN-STM-1).
func isStatement(v jsontext.Value) bool {
	if !only(v, []string{"format", "roots", "time", "key_id", "signature"}, []string{"base", "filter", "withheld", "requires"}) ||
		!jsontext.IsIJSON(v) {
		return false
	}
	if name := field(v, "format"); name.Kind != jsontext.String || name.Str != statementFormat || !ops.IsRefs(field(v, "roots")) {
		return false
	}
	if base, ok := v.Get("base"); ok && !ops.IsRefs(base) {
		return false
	}
	if flt, ok := v.Get("filter"); ok && !filter.IsFilter(flt) {
		return false
	}
	if withheld, ok := v.Get("withheld"); ok && !isDigests(withheld) {
		return false
	}
	if requires, ok := v.Get("requires"); ok && !isDigests(requires) { // SGN-STM-5: one or more references, no duplicate
		return false
	}
	return isTime(field(v, "time")) && isKeyID(field(v, "key_id")) && isSignature(field(v, "signature"))
}

// isKeySet checks the form of a key set document (SGN-KEY-4).
func isKeySet(v jsontext.Value) bool {
	if !only(v, []string{"format", "version", "keys", "signature"}, []string{"compromised", "root"}) || !jsontext.IsIJSON(v) {
		return false
	}
	name, keys := field(v, "format"), field(v, "keys")
	version, isInt := field(v, "version").Int()
	if name.Kind != jsontext.String || name.Str != keysFormat || !isInt || version < 1 || version > maxVersion ||
		keys.Kind != jsontext.Array || !isSignature(field(v, "signature")) {
		return false
	}
	if root, ok := v.Get("root"); ok && !isPublicKey(root) {
		return false
	}
	ids := map[string]bool{}
	for _, key := range keys.Arr {
		id := field(key, "key_id")
		if !only(key, []string{"key_id", "public_key"}, nil) || !isKeyID(id) || !isPublicKey(field(key, "public_key")) || ids[id.Str] {
			return false
		}
		ids[id.Str] = true
	}
	marks, has := v.Get("compromised")
	if !has {
		return true
	}
	if marks.Kind != jsontext.Array || len(marks.Arr) == 0 || ops.HasDuplicate(marks.Arr) {
		return false
	}
	for _, mark := range marks.Arr {
		if !isKeyID(mark) || ids[mark.Str] {
			return false
		}
	}
	return true
}

// SignedBytes returns the signed bytes of a statement or of a key set document: the `format`, one line
// feed byte, then the RFC 8785 encoding of the object without `signature` (SGN-SIG-1).
func SignedBytes(v jsontext.Value) []byte {
	body := make([]jsontext.Member, 0, len(v.Obj))
	for _, mem := range v.Obj {
		if mem.Key != "signature" {
			body = append(body, mem)
		}
	}
	out := append([]byte(field(v, "format").Str), '\n')
	return append(out, canon.Canonical(jsontext.O(body...))...)
}

// Verify is the check of SGN-SIG-2 for the 32 bytes of a public key, the signed bytes and the bytes of a
// signature. For a valid public key (SGN-SIG-3), ed25519.Verify is the check of the other conditions: it
// refuses an `S` that is not less than `L`, and it compares the encoding of `[S]B - [k]A` with `R`.
func Verify(key, message, signature []byte) bool {
	return len(signature) == ed25519.SignatureSize && ValidPublicKey(key) && ed25519.Verify(ed25519.PublicKey(key), message, signature)
}

// signaturePasses is the check of SGN-SIG-2 for a signed object and the text of a public key.
func signaturePasses(v jsontext.Value, publicKey string) bool {
	key, isKey := coded(jsontext.S(publicKey), 32)
	signature, isSignature := coded(field(v, "signature"), 64)
	return isKey && isSignature && Verify(key, SignedBytes(v), signature)
}

// trustOf returns each part of the trust state that the reader gives, from one state (ops.TrustState).
func trustOf(r ops.Reader) map[string]string {
	if state, ok := r.(ops.TrustState); ok {
		return state.Trust()
	}
	return nil // a storage with no trust state has no root key
}

// stored returns the value of a text that the store wrote in the trust state.
func stored(text string) jsontext.Value {
	value, formError := jsontext.Parse([]byte(text), jsontext.Strict)
	if formError != nil {
		ops.Raise(formError)
	}
	return value
}

// sameList tells if two values are lists with the same strings in the same order, or are both absent.
func sameList(a jsontext.Value, hasA bool, b jsontext.Value, hasB bool) bool {
	if hasA != hasB || len(a.Arr) != len(b.Arr) {
		return false
	}
	for i := range a.Arr {
		if a.Arr[i].Str != b.Arr[i].Str {
			return false
		}
	}
	return true
}

// isStatementOf tells if a statement is the statement of a bundle (SGN-STM-2).
func isStatementOf(statement, bundle jsontext.Value) bool {
	for _, name := range []string{"roots", "base", "withheld"} {
		a, hasA := statement.Get(name)
		b, hasB := bundle.Get(name)
		if !sameList(a, hasA, b, hasB) {
			return false
		}
	}
	a, hasA := statement.Get("filter")
	b, hasB := bundle.Get("filter")
	return hasA == hasB && (!hasA || bytes.Equal(canon.Canonical(a), canon.Canonical(b)))
}

// statementChecks does the checks of SGN-IMP-2, in their order. The first check that fails stops the
// import. It uses the trust state at the start of the call (SGN-IMP-1).
func statementChecks(c *ops.Call, bundle jsontext.Value) {
	// A writer store has no trust state (SGN-PRF-4). A device store or a local output store that cannot read
	// its trust state does no import, because rule 1 would accept each bundle with no statement.
	if _, reads := c.S.(ops.TrustState); !reads && c.Store.Role != ops.Writer {
		ops.Raise(errNoTrust)
	}
	statement, has := bundle.Get("statement")
	trust := trustOf(c.S) // one read: each check uses the same state (SGN-IMP-1)
	_, hasRoot := trust[ops.TrustRoot]
	switch {
	case !has && !hasRoot:
		return // rule 1: the import of the base profile
	case !has:
		ops.Fail("statement_required") // rule 2
	case !hasRoot:
		ops.Fail("trust_root_absent") // rule 3
	}
	id := field(statement, "key_id").Str
	if marks, ok := trust[ops.TrustCompromised]; ok && contains(ops.Strings(stored(marks)), id) {
		ops.Fail("compromised_key") // rule 4
	}
	publicKey, known := "", false
	if text, ok := trust[ops.TrustKeys]; ok {
		for _, key := range field(stored(text), "keys").Arr {
			if field(key, "key_id").Str == id {
				publicKey, known = field(key, "public_key").Str, true
			}
		}
	}
	if !known {
		ops.Fail("unknown_key") // rule 5
	}
	if !signaturePasses(statement, publicKey) {
		ops.Fail("signature_invalid") // rule 6
	}
	if !isStatementOf(statement, bundle) {
		ops.Fail("statement_mismatch") // rule 7
	}
}

// signedContent is the check of SGN-IMP-4: each descriptor of the bundle is in the signed set, and a
// descriptor of the signed set names each payload digest of the bundle. Each descriptor passed its checks.
func signedContent(statement jsontext.Value, checked []write.Checked, data map[string][]byte) {
	batch := make(map[string]jsontext.Value, len(checked))
	for _, x := range checked {
		batch[x.Ref] = x.Desc
	}
	reached, named := map[string]bool{}, map[string]bool{}
	todo := ops.Strings(field(statement, "roots"))
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		desc, inBundle := batch[ref]
		if !inBundle || reached[ref] {
			continue
		}
		reached[ref] = true
		todo = append(todo, check.Targets(desc)...)
		for _, p := range check.Payloads(desc) {
			named[p.Digest] = true
		}
	}
	unsigned, extra := []string{}, false
	for ref := range batch {
		if !reached[ref] {
			unsigned = append(unsigned, ref)
		}
	}
	for digest := range data {
		extra = extra || !named[digest]
	}
	if len(unsigned) > 0 || extra {
		sort.Strings(unsigned)
		panic(envelope.FailRefs(unsigned, "unsigned_content"))
	}
}

// trustUpdate runs one change of the trust state as one update: all or none (SGN-KEY-5, STS-MAL-2).
func trustUpdate(c *ops.Call, change func(tx ops.Tx, put func(part, value string))) {
	c.S.Update(func(tx ops.Tx) {
		update, ok := tx.(ops.TrustUpdate)
		if !ok {
			ops.Raise(errNoTrust)
		}
		change(tx, update.PutTrust)
	})
}

type trustError string

func (e trustError) Error() string { return string(e) }

const errNoTrust = trustError("the storage of the device store has no trust state (SGN-KEY-1)")

const errNoRequirements = trustError("the storage of the device store has no requirement record (SGN-SET-5)")

// DeclareStatementRoot is the operation `declare_statement_root` (SGN-KEY-2, SGN-KEY-3).
func DeclareStatementRoot(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Req("root_key", isPublicKey)}, nil, nil)
	key := field(c.Request, "root_key").Str
	trustUpdate(c, func(tx ops.Tx, put func(part, value string)) {
		// The read is in the update, so two calls at the same time do not both write a root key.
		switch root, has := trustOf(tx)[ops.TrustRoot]; {
		case !has:
			put(ops.TrustRoot, key)
		case root != key:
			ops.Fail("root_mismatch")
		}
	})
	return c.Envelope("ok", nil, nil)
}

// RotateStatementKeys is the operation `rotate_statement_keys` (SGN-KEY-4 to SGN-KEY-6).
func RotateStatementKeys(c *ops.Call) envelope.Envelope {
	c.Strict([]ops.Field{ops.Req("key_set", func(jsontext.Value) bool { return true })}, nil, nil)
	document := field(c.Request, "key_set")
	if !isKeySet(document) {
		ops.Fail("field_type")
	}
	text := string(canon.Canonical(document))
	trustUpdate(c, func(tx ops.Tx, put func(part, value string)) { // the checks of SGN-KEY-6, in their order
		trust := trustOf(tx)
		root, has := trust[ops.TrustRoot]
		if !has {
			ops.Fail("trust_root_absent") // rule 1
		}
		current, hasKeys := trust[ops.TrustKeys]
		if hasKeys && current == text {
			return // rule 2: the store accepted these bytes before
		}
		if !signaturePasses(document, root) {
			ops.Fail("signature_invalid") // rule 3: the root key of before the call
		}
		version, _ := field(document, "version").Int()
		held := int64(0)
		if hasKeys {
			held, _ = field(stored(current), "version").Int()
		}
		if version <= held {
			ops.Fail("key_set_version") // rule 4
		}
		put(ops.TrustKeys, text) // SGN-KEY-5
		if added := field(document, "compromised").Arr; len(added) > 0 {
			marks := map[string]bool{}
			if old, ok := trust[ops.TrustCompromised]; ok {
				for _, id := range ops.Strings(stored(old)) {
					marks[id] = true
				}
			}
			for _, id := range added {
				marks[id.Str] = true
			}
			ids := make([]string, 0, len(marks))
			for id := range marks {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			put(ops.TrustCompromised, string(canon.Canonical(jsontext.Strings(ids))))
		}
		if next, ok := document.Get("root"); ok {
			put(ops.TrustRoot, next.Str)
		}
	})
	return c.Envelope("ok", nil, nil)
}

// declaresSigned tells if the store declares the signed bundle profile, so that a bundle can have a
// statement (SGN-PRF-1).
func declaresSigned(c *ops.Call) bool { return c.Store.Profiles[kinds.SignedProfile] }
