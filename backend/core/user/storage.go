package user

import "context"

// The states of a revision and of a request (USR-REC-1, USR-REQ-1).
const (
	Live         = "live"
	Open         = "open"
	Committed    = "committed"
	Acknowledged = "acknowledged"
	Erased       = "erased"
)

// States has the states of a request.
var States = []string{Open, Committed, Acknowledged, Erased}

// Generation is the generation of a store (USR-ID-2).
type Generation struct {
	Number int64
	ID     string
}

// Head has the values of the store that are not a record or a request.
type Head struct {
	StoreID    string
	Generation Generation
	Sequence   int64
	LastNumber int64
	// Writer is the grant that has the writer role, or an empty string.
	Writer string
	// Start is the start of the life of the grant, in seconds from 1970-01-01T00:00:00Z. Life is in seconds.
	Start float64
	Life  int64
	// Superseded is the newest generation that the store got from the application, or the number 0. With a number, the store
	// is read only (USR-WRT-7).
	Superseded Generation
}

// Source names one revision, or one request if Request is not empty (USR-REC-6).
type Source struct {
	Key      string
	Revision int64
	Request  string
}

// Revision is one revision of a key. An erased revision has only Key, Number and State.
type Revision struct {
	Key     string
	Number  int64
	State   string
	Type    string
	Value   []byte
	Sources []Source
	Request string
}

// Intent is the input of a request (USR-REQ-2).
type Intent struct {
	Type    string
	Input   []byte
	Affects []string
	Sources []Source
}

// Change names the new revision that a commit wrote.
type Change struct {
	Key      string
	Revision int64
}

// Receipt is the decision of a request and the changes that it made (USR-CMT-6).
type Receipt struct {
	Type       string
	Decision   []byte
	Sources    []Source
	Writes     []Change
	Erases     []Change
	Sequence   int64
	Generation Generation
}

// Request is the record of one decision. Number is 0 for a request with no intent. An erased request has only Key,
// Number and State.
type Request struct {
	Key     string
	Number  int64
	State   string
	Intent  *Intent
	Receipt *Receipt
}

// Erase is one erase entry (USR-ERS-7).
type Erase struct {
	Key        string
	Revision   int64
	Sequence   int64
	Position   int64
	Generation Generation
}

// Tx is one transaction. Its reads are of one state of the store. A method that fails calls ops.Raise.
type Tx interface {
	Head() Head
	// Current returns the number of the current revision of a key, or 0.
	Current(key string) int64
	Revision(key string, number int64) (Revision, bool)
	// List returns the current revision of each key with the prefix and after `after`, in the order of the UTF-8
	// bytes. It returns `most` revisions or less. A negative `most` is no limit.
	List(prefix, after string, most int64) []Revision
	Request(key string) (Request, bool)
	RequestNumber(number int64) (Request, bool)
	// Requests returns the requests with an intent, in one of the states and with a number after `after`, in the
	// order of the numbers. `most` is as in List.
	Requests(states []string, after, most int64) []Request
	// Erases returns the erase entries with a sequence after `after`, in the order of the sequence and the position.
	Erases(after int64) []Erase
	// LiveLinks calls `revision` for each live revision and `request` for each request that is not erased, with
	// their links and the writes of a receipt. It does not give a Value, an Input or a Decision.
	LiveLinks(revision func(Revision), request func(Request))
	// Each calls `revision` for each revision, in the order of the UTF-8 bytes of the key and then of the number. Then it
	// calls `request` for each request, in the order of the UTF-8 bytes of the request key (USR-BAK-2).
	Each(revision func(Revision), request func(Request))

	SetHead(Head)
	// PutRevision writes a revision in the place of the revision with the same key and number, if there is one.
	PutRevision(Revision)
	// PutRequest writes a request in the place of the request with the same key, if there is one. An intent and a receipt
	// do not change after their first write, other than at an erase.
	PutRequest(Request)
	AddErase(Erase)
}

// Sealing is a Tx that can keep the content in a sealed form (USR-SEA-1). Seals tells if the data key can make `count` more
// seals (USR-SEA-4). State gives the number and the state of a revision or of a request and reads no content, so it also
// works if the check of the content fails.
type Sealing interface {
	Seals(count int64) bool
	State(s Source) (number int64, state string, has bool)
}

// The values of the field `cleanup` (USR-SEA-7).
const (
	Complete = "complete"
	Pending  = "pending"
)

// Cleaner is a Tx that knows if bytes of a committed erase can still be in the files of the store. For a Tx that is not a
// Cleaner, the field `cleanup` is `pending`, because nothing shows that the bytes are not there.
type Cleaner interface{ Cleanup() string }

// Storage is the stored form of one user store.
type Storage interface {
	// View runs f on one state of the store. Update runs f in one transaction in the serial order of the store
	// (USR-PRF-8), and commits it if f returns. A panic of f ends the transaction with no change.
	View(ctx context.Context, f func(Tx))
	Update(ctx context.Context, f func(Tx))
}
