package ops

import (
	"sort"

	"github.com/mohanraj00/aavanam/backend/core/kinds"
)

// row is one row of the operation table of document 03.
type row struct {
	document string
	partial  bool // the row has the status `partial` (STS-ENV-3)
}

// table has each operation of the base profile that is not reserved (the operation table of document 03).
var table = map[string]row{
	"put":               {"02", false},
	"open_context":      {"08", false},
	"close_context":     {"08", false},
	"get":               {"09", false},
	"query_data":        {"09", true},
	"search":            {"09", true},
	"context_bundle":    {"09", true},
	"evidence":          {"06", true},
	"remove":            {"06", false},
	"removals":          {"06", false},
	"coverage":          {"07", true},
	"observations":      {"07", true},
	"execution_inputs":  {"10", false},
	"build_inputs":      {"10", false},
	"render":            {"14", true},
	"compare":           {"12", true},
	"impact":            {"12", true},
	"stale_inputs":      {"12", false},
	"stale_inputs_many": {"12", true},
	"create_snapshot":   {"13", false},
	"create_candidate":  {"13", false},
	"publish":           {"13", false},
	"publications":      {"13", false},
	"export":            {"11", false},
	"import":            {"11", false},
	"activate_set":      {"11", false},
	"active_set":        {"11", false},
	"snapshot_changes":  {"17", true},
	"item_history":      {"17", true},
	"gc_collect":        {"17", false},
	"list_items":        {"18", true},
	"read":              {"20", false},
	"read_many":         {"20", true},
	"search_text":       {"20", true},
	"producer_put":      {"19", false},
	"producer_get":      {"19", false},
	"producer_forget":   {"19", false},
	"producer_removals": {"19", false},
	"producer_append":   {"19", false},
	"producer_read":     {"19", false},
	"producer_keys":     {"19", false},
	"producer_logs":     {"19", false},
}

// The limits of `stale_inputs_many` (CHG-BAT-4, CHG-BAT-1). They are the same for each store.
const (
	StaleManyMaxLocks     = 1000
	StaleManyMaxTotalRefs = 100000
)

// The limits of `read_many` (CRD-MANY-4). They are the same for each store.
const (
	ReadManyMaxRefs            = 1000
	ReadManyMaxPayloadBytes    = 16777216
	ReadManyMaxDescriptorBytes = 16777216
)

// readBinding has the operations of the network read binding, which do not write or remove content
// (NET-SCP-1). The binding has `semantic_search` only for a store that declares the retrieval index profile. For
// each other store, the operation is a reserved operation (NET-SCP-2).
var readBinding = map[string]bool{
	"open_context": true, "close_context": true, "get": true, "query_data": true, "search": true, "context_bundle": true, "evidence": true,
	"coverage": true, "observations": true, "render": true, "compare": true, "impact": true, "stale_inputs": true, "stale_inputs_many": true, "list_items": true,
	"read": true, "read_many": true, "search_text": true, "snapshot_changes": true, "item_history": true, "publications": true, "export": true,
	"semantic_search": true,
}

// Reserved has the profile of each reserved operation (RSV-LST-1). A store of the base profile does not
// support these operations (STS-MAL-5, RSV-RSP-1). `gc_collect` is an operation of the base profile from
// minor version 14, so it is not in this table (RSV-LST-5).
var Reserved = map[string]string{
	"workspace_open":             "aavanam/workspace/v1",
	"workspace_append":           "aavanam/workspace/v1",
	"workspace_read":             "aavanam/workspace/v1",
	"lease_acquire":              "aavanam/lease/v1",
	"lease_release":              "aavanam/lease/v1",
	"open_cross_catalog_context": "aavanam/cross-catalog/v1",
	"query_build_inputs":         "aavanam/query-build/v1",
	"semantic_search":            "aavanam/semantic-index/v1",
	"declare_signed_collection":  "aavanam/signed-activation/v1",
	"rotate_key_set":             "aavanam/signed-activation/v1",
	"publish_signed":             "aavanam/signed-activation/v1",
	"rotate_root":                "aavanam/signed-activation/v1",
	"mark_compromise":            "aavanam/signed-activation/v1",
	"declare_statement_root":     kinds.SignedProfile, // RSV-LST-6
	"rotate_statement_keys":      kinds.SignedProfile,
}

// Capabilities has each capability of the capability table and the operations that need it (CTX-PRJ-1).
var Capabilities = map[string][]string{
	"aavanam/data/v1":    {"query_data"},
	"aavanam/lexical/v1": {"search"},
	"aavanam/locks/v1":   {"execution_inputs", "build_inputs"},
	"aavanam/export/v1":  {"export"},
	TextV1:               {"search_text"},
	TextV2:               {"search_text"},
}

// The word rules of `search_text` (CRD-TXT-10). The name of a rule is also the name of the capability that a
// request with this rule needs.
const (
	TextV1 = "aavanam/text/v1"
	TextV2 = "aavanam/text/v2"
)

// profileRow is the row of an operation that a profile gives to a store that declares the profile.
type profileRow struct {
	profile string
	row
}

// profileTable has the operation table of each profile (IDX-PRF-4, SGN-PRF-3). For a store that declares the
// profile, the row replaces the row of document 03, so the operation is not a reserved operation (RSV-LST-4,
// RSV-LST-6).
var profileTable = map[string]profileRow{
	"semantic_search":        {kinds.IndexProfile, row{"24", true}},
	"declare_statement_root": {kinds.SignedProfile, row{"26", false}},
	"rotate_statement_keys":  {kinds.SignedProfile, row{"26", false}},
}

// trustOperations has the operations that change the trust state. Only a device store has them (SGN-PRF-4).
var trustOperations = map[string]bool{"declare_statement_root": true, "rotate_statement_keys": true}

// ProfileCapabilities has the rows that each profile adds to the capability table (IDX-PRF-4).
var ProfileCapabilities = map[string]map[string][]string{
	kinds.IndexProfile: {"aavanam/semantic-index/v1": {"semantic_search"}},
}

// ProfileOperations returns the operations of the operation table of a profile, in ascending order.
func ProfileOperations(profile string) []string {
	var out []string
	for operation, r := range profileTable {
		if r.profile == profile {
			out = append(out, operation)
		}
	}
	sort.Strings(out)
	return out
}
