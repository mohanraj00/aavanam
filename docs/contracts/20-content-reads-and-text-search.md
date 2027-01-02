# Content reads and text search

State: normative. Prefix: `CRD`. Profile: `aavanam/base/v1`.

## Scope

This document defines the read contract. A content read gives the descriptor and the bytes of one member of a read context, with an optional selector. A text search gives the locations of a word sequence in the text artifacts of a read context. A consumer reads the bytes of a location with a content read. Semantic search stays reserved (RSV-RSP-2).

The rules of this document use only the members and the roots of the read context, the descriptors and the payload bytes. They do not use a section, a catalog record or the backend of the store. Thus a writer store and a device store with the same members give the same results (BUN-CLS-3).

## Topics

| Topic | Subject |
|---|---|
| `READ` | The content read of one member |
| `MANY` | The content read of many members in one call |
| `SEL` | The selector forms of a read |
| `TXT` | The text search, its candidates and its match rules |
| `ORD` | The order and the pages of a text search |
| `SRV` | Serving contexts and Evidence material |
| `LOC` | Search items are locations, not values |

## Clauses

### Content read

**CRD-READ-1.** The request of `read` has the fields `context` (CTX-OPN-3) and `ref`, a reference. It can also have the field `selector`, a selector (REL-SEL-1). The store checks the request in this order, and stops at the first check that fails. In each case, the result has no items (STS-ENV-3 rule 1).

1. If the request has a field that is not in this clause, the result has status `failed` and reason `unknown_field`.
2. If the request does not have `context` or `ref`, the result has status `failed` and reason `field_count`.
3. If a value does not agree with its type, the result has status `failed` and reason `field_type`. If `selector` has a profile of the table of CRD-SEL-1, and its fields do not agree with that profile, the reason is also `field_type`.
4. If the read context expired, the result has status `failed` and reason `context_expired`.

**CRD-READ-2.** If the request passes the checks of CRD-READ-1, the result has one item. The store checks the item in these steps, in this order. It stops at the first check that fails, and the item has the reason of that check only. The `refs` of the reason name `ref`. STS-ENV-3 gives the envelope status. CRD-READ-6 adds the check of the stored descriptor after step 1.

1. Reference: QRY-GET-2 gives `unknown_ref` or `not_in_context`.
2. Selector: CRD-SEL-2 gives `unsupported_selector`.
3. Profile: CRD-SEL-5 gives `unsupported_profile`.
4. Payload bytes: if the descriptor has a `payload` field, and its bytes are not in the store, the item has status `not_found` and reason `payload_missing`.
5. Payload form: CRD-SEL-4 and CRD-SEL-5 give `payload_form`.
6. Range: CRD-SEL-3, CRD-SEL-4 and CRD-SEL-5 give `selector_range`.

**CRD-READ-3.** If no check of CRD-READ-2 fails, the item has status `ok` and the fields `ref`, `kind`, `descriptor`, `selector`, `data` and `row`. An item that is not `ok` has no other field.

1. `kind` is the kind of the member.
2. `descriptor` is the descriptor of the member, as a JSON object. Its fields and values are the fields and values of the canonical form (IDN-CAN-1).
3. `selector` is the `selector` of the request, or null if the request has none.
4. `data` is the base64 text (RFC 4648 section 4) of the selected bytes. Without a selector, the selected bytes are all the payload bytes. If the request has no selector and the descriptor has no `payload` field, `data` is null. If the selector has the profile `aavanam/row/v1`, `data` is null.
5. `row` is the selected row of CRD-SEL-5, or null for each other read.

**CRD-READ-4.** `read` does not need a capability (CTX-PRJ-1). A projection does not hide a member (CTX-PRJ-5). `read` reads only the member that the request names. It does not read a reference of the member, and it gives no item for one. A consumer reads a referenced object with a second `read`.

**CRD-READ-5.** `read` gives exact bytes. It does not decode, parse, convert or normalize the bytes of an `artifact`, `runtime-profile` or `receipt` payload (KND-OPQ-2). It reads the payload of a kind of KND-OPQ-1 only as CRD-SEL-4 and CRD-SEL-5 give. `read` does not change the store.

**CRD-READ-6.** If the reference passes step 1 of CRD-READ-2, the store checks the descriptor of the member before step 2. If the store does not have the descriptor, or the descriptor does not agree with its reference (CTX-CHK-1), the item has status `failed` and reason `descriptor_mismatch`. The `refs` of the reason name `ref`. This check does not need the check of the read context (CTX-CHK-3). Thus a damaged descriptor does not stop the read of a different member. In a layered context, a store can need the descriptors of the base snapshot, of the layer and of their members to find the members (LYR-PRE-1). CTX-CHK-2 applies to a damaged descriptor of these. A minor version of the base profile before 25 does not have this check.

### Content read of many members

**CRD-MANY-1.** The request of `read_many` has these fields. The operation is in the base profile from minor version 25.

| Field | Value | Count |
|---|---|---|
| `context` | The identity of a read context (CTX-OPN-3) | `1` |
| `refs` | A list of references. A reference can occur more than one time | `1..n` |
| `descriptors_only` | `true` or `false`. The default is `false` | `0..1` |

The store checks the request in this order, and stops at the first check that fails. In each case, the result has no items (STS-ENV-3 rule 1).

1. If the request has a field that is not in the table, the result has status `failed` and reason `unknown_field`. The operation has no selector.
2. If the request does not have `context` or `refs`, or `refs` is an empty list, the result has status `failed` and reason `field_count`.
3. If a value does not agree with its type, the result has status `failed` and reason `field_type`.
4. If the read context expired, the result has status `failed` and reason `context_expired`.

**CRD-MANY-2.** If the request passes the checks of CRD-MANY-1 and the limits of CRD-MANY-4, the result has one item for each entry of `refs`, in the order of `refs`. A reference that occurs two times has two items. The status and the reasons of each item MUST be the status and the reasons that `read` gives for the same `context` and `ref` with no selector (CRD-READ-2, CRD-READ-6). This includes `payload_missing`, also if `descriptors_only` is `true`. An item that is not `ok` does not change a different item. If `read` gives a failure of the operation as a whole for an entry (CTX-CHK-2), `read_many` gives this failure, with no items.

**CRD-MANY-3.** An `ok` item has the fields of CRD-READ-3 with the values that `read` gives with no selector. If `descriptors_only` is `true`, an `ok` item has only the fields `ref`, `kind` and `descriptor`. It MUST NOT have `selector`, `data` or `row`, because null in `data` states that the member has no payload. An item that is not `ok` has no other field.

**CRD-MANY-4.** `read_many` has three limits. They are the same for each store.

1. The number of entries of `refs` is 1000 or less.
2. The payload sum is 16777216 bytes or less. The payload sum is the sum of the `size` values of the `payload` fields of the descriptors of the `ok` items. An entry that occurs two times counts two times. If `descriptors_only` is `true`, this limit does not apply.
3. The descriptor sum is 16777216 bytes or less. The descriptor sum is the sum of the byte lengths of the canonical forms (IDN-CAN-1) of the descriptors of the `ok` items. An entry that occurs two times counts two times. This limit also applies if `descriptors_only` is `true`.

If a request is above a limit, a declared bound stopped the operation. The result has status `failed` and reason `incomplete_result`, with no items (STS-ENV-3 rule 3). The store MUST NOT give a part of the items, and it MUST NOT give `partial` for a limit. The store checks limit 1 after the checks of CRD-MANY-1 and before it reads an entry. It checks limits 2 and 3 after the checks of each entry. It can check them before it loads the payload bytes.

**CRD-MANY-5.** STS-ENV-3 gives the envelope status. If each item is `ok`, the status is `ok`. If one or more items are `ok` and one or more items are not `ok`, the status is `partial` with reason `items_not_ok`. If no item is `ok`, rule 6 gives the status. A consumer MUST NOT use a `partial` result as a complete result (STS-SET-4). It reads the status of each item.

**CRD-MANY-6.** `read_many` does not need a capability, and it reads only the members that the request names (CRD-READ-4). It gives exact bytes, and it does not change the store (CRD-READ-5). Where a clause tells a consumer to use `read` for the content of a location, for example DSC-LOC-1 and CRD-LOC-1, the consumer can use `read_many`.

### Selector forms

**CRD-SEL-1.** `read` supports the selector profiles in this table, and no other profile:

| Profile | Fields | Target |
|---|---|---|
| `aavanam/bytes/v1` | `selector_profile`, `start`, `end` (REL-SEL-3) | A member with a `payload` field |
| `aavanam/nfc-text/v1` | `selector_profile`, `start`, `end` (ADP-SEL-4) | A `reading` |
| `aavanam/row/v1` | `selector_profile`, `index` | A `data-resource` |

For `aavanam/row/v1`, `index` is an integer of 0 or more. A selector of this profile with a different field, a missing field or a different value does not agree with its type (CRD-READ-1 step 3).

**CRD-SEL-2.** If the profile of `selector` is not in the table of CRD-SEL-1, or the member is not a target of the profile, the item has status `unsupported` and reason `unsupported_selector` (REL-SEL-2). The store MUST NOT apply a different selector, and MUST NOT give the whole member in its place. The profiles of REL-SEL-5 are not in the table.

**CRD-SEL-3.** A selector of profile `aavanam/bytes/v1` selects the payload bytes from offset `start` up to offset `end`, without the byte at `end` (REL-SEL-3). If `end` is more than the payload size, the item has status `failed` and reason `selector_range` (REL-SEL-4). The store does not check the form of the payload.

**CRD-SEL-4.** A selector of profile `aavanam/nfc-text/v1` selects the UTF-8 bytes of the code points from `start` up to `end`, without the code point at `end`. ADP-SEL-4 gives `payload_form` for a payload that is not valid UTF-8 in NFC, and `selector_range` for a range that ends after the last code point.

**CRD-SEL-5.** A selector of profile `aavanam/row/v1` selects one row of a table. If the store does not support the `data_profile` of the member, DAT-PRF-2 gives `unsupported_profile`. Under `aavanam/table/v1`, DAT-TBL-3 gives `payload_form`. If `index` is the number of rows or more, the item has status `failed` and reason `selector_range`. If not, `row` is the row at the position `index` in the table order (DAT-TBL-2), as an object in the form of QRY-DAT-3 step 2.

### Text search

**CRD-TXT-1.** (withdrawn) CRD-TXT-8 adds the optional field `filter`. The query check of step 3 stays the same.

**CRD-TXT-8.** The request of `search_text` MUST have the fields `context` (CTX-OPN-3) and `query`, a string of 1 to 1024 Unicode scalar values. It MAY also have these fields. It MUST NOT have other fields.

| Field | Value |
|---|---|
| `offset` | An integer of 0 or more. The default is 0 |
| `limit` | An integer of 1 or more. If it is absent, the request has no bound |
| `filter` | A filter (DSC-FLT-8) |
| `word_rule` | `aavanam/text/v1` or `aavanam/text/v2` (CRD-TXT-10). The default is `aavanam/text/v1`. A minor version of the base profile before 27 does not have this field |

The store MUST check the request in this order and stop at the first check that fails. In each case, the result MUST have no items (STS-ENV-3 rule 1).

1. If the request has a field that is not in this clause, the result has status `failed` and reason `unknown_field`.
2. If the request does not have `context` or `query`, the result has status `failed` and reason `field_count`.
3. If a value does not agree with its type, the result has status `failed` and reason `field_type`. A string with a surrogate code point does not agree with the type of `query`. If the query has no word under the word rule of the request (CRD-TXT-10), or more than 32 words, the reason is also `field_type`.
4. If the read context expired, the result has status `failed` and reason `context_expired`.
5. If the context does not have the capability with the name of the word rule of the request, CTX-PRJ-4 gives `capability_unavailable`. The reason names this capability. The request does not need the other capability of the two.

**CRD-TXT-2.** The candidates are the members of the read context of kind `artifact` that have a text media type. The store reads the media type from the field `media_type` of the `payload` of the descriptor. It does not read a media type from the payload bytes. The store does these steps on the media type:

1. It keeps the part before the first `;`, or all of the value if it has no `;`.
2. It removes each ASCII space (byte 32) at the start and at the end of this part.
3. It changes each byte of `A` to `Z` into the byte of `a` to `z`.

The media type is a text media type if the result starts with `text/` and has one or more bytes after `text/`. The store does not use a `charset` parameter, and it does not decode the payload. Thus it scans a payload with `charset=utf-16` as bytes. A member of a different kind is not a candidate, also if its payload is text.

**CRD-TXT-3.** This clause gives the word rule `aavanam/text/v1`, which CRD-TXT-11 changes for `aavanam/text/v2`. The word rule and the case rule apply to bytes. They do not decode UTF-8.

1. A word byte is a byte of an ASCII letter (`A` to `Z`, `a` to `z`), a byte of an ASCII digit (`0` to `9`), or a byte of value 128 or more. Each other byte is a separator. Byte 0 is a separator.
2. A word is a maximal sequence of word bytes. Its start is the offset of its first byte. Its end is the offset after its last byte.
3. The folded form of a word changes each byte of `A` to `Z` into the byte of `a` to `z`. It changes no other byte. Thus the case rule is ASCII only.
4. The words of the query are the words of the UTF-8 bytes of `query`, in their order. The separators of the query have no effect. Thus the query `a-b`, the query `a b` and the query `A OR b` have the words `a b`, `a b` and `a or b`.

A backend can use an index to select the payloads that it scans. The index MUST NOT drop a candidate that has a match (CRD-TXT-4). It can give a candidate that has no match, because the scan of the payload bytes removes it. The backend MUST get each word, each offset and each match from the payload bytes, not from the index. The SQLite FTS5 `ascii` tokenizer uses the same word bytes, but it can cut a long word. Thus a backend with an FTS5 index MUST NOT index the words themselves, and it MUST NOT use the query syntax of FTS5 on the request text. Document 21 gives an FTS5 index that agrees with this clause (DEV-FTS-3, DEV-FTS-4).

**CRD-TXT-4.** A match is a word of a candidate payload where the folded forms of this word and of the next N - 1 words are equal to the folded forms of the N words of the query, in the same order. The separators between the words do not change a match. Two matches can overlap. For example, the query `a a` has two matches in the payload `a a a`, at offsets 0 and 2. The locator of a match is a selector of profile `aavanam/bytes/v1`. Its `start` is the start of the first matched word, and its `end` is the end of the last matched word. Thus a `read` with the locator gives the matched bytes (CRD-SEL-3).

**CRD-TXT-5.** If the payload bytes of a candidate are not in the store, the candidate gives one item with status `not_found` and reason `payload_missing`. The `refs` of the reason name the candidate. The store does not skip the candidate.

**CRD-TXT-6.** Each match gives one item with status `ok` and the fields `ref`, `snapshots` and `selector`.

1. `ref` is the candidate.
2. `snapshots` is the list of each root of the read context of kind `snapshot` whose closure has the candidate (KND-DEP-3), in ascending string order and with no duplicate. The list is empty if no snapshot root has the candidate, for example in a context with only a knowledge-unit root.
3. `selector` is the locator of CRD-TXT-4.

An item of CRD-TXT-5 has no field other than `status` and `reasons`.

**CRD-TXT-7.** A word comparison is a byte comparison. It is not a parse, an interpretation or a decode of the payload in the sense of KND-OPQ-1 and KND-OPQ-2. The store does not use the format of an `artifact` payload, for example its markup or its syntax. `search_text` does not change the store.

**CRD-TXT-10.** A word rule gives the words of a payload and of a query. The field `word_rule` of the request names it:

| Word rule | Words |
|---|---|
| `aavanam/text/v1` | CRD-TXT-3. Each byte of value 128 or more is a word byte, so a typographic mark is a part of the word next to it |
| `aavanam/text/v2` | CRD-TXT-11. A punctuation mark, a symbol or a space outside ASCII is a separator |

The store MUST use the word rule of the request for the query and for each payload. CRD-TXT-4 to CRD-TXT-7 and CRD-TXT-9 apply to the words of this rule. Thus one request can give different items under the two rules, and a request without `word_rule` keeps its items. The store MUST NOT use a different rule if the rule of the request gives no match.

**CRD-TXT-11.** The word rule `aavanam/text/v2` is the rule of CRD-TXT-3 with one change. A separator sequence is the UTF-8 encoding of one code point of the list of CRD-TXT-12. Each byte of a separator sequence is a separator, and not a word byte. Each other byte of value 128 or more is a word byte.

1. The rule compares bytes. It does not check that a payload is valid UTF-8. A byte that is not in a complete separator sequence is a word byte if its value is 128 or more, also if it is not valid UTF-8. Two separator sequences cannot overlap, because the first byte of a UTF-8 encoding is never a later byte of one.
2. A letter, a mark or a number outside ASCII stays a part of a word. A code point that Unicode 17.0.0 does not assign and a private use code point also stay a part of a word.
3. The folded form of a word is the folded form of CRD-TXT-3 rule 3. Only `A` to `Z` are folded. Thus `É` and `é` are different, and a composed letter and its decomposed form are different. The store does not normalize a payload or a query.
4. The rule does not find the words of continuous text with no separator, for example Chinese, Japanese or Thai text. A sequence of such letters is one word.

For example, the payload `The term “boat” means a ship` has the word `boat` under this rule, and the word `“boat”` under `aavanam/text/v1`. The query `“` has no word under this rule.

**CRD-TXT-12.** The list of the separator code points has the code points U+0080 and more with one of these general categories of Unicode 17.0.0: `Pc`, `Pd`, `Ps`, `Pe`, `Pi`, `Pf`, `Po`, `Sm`, `Sc`, `Sk`, `So`, `Zs`, `Zl`, `Zp`, `Cc` and `Cf`. It has these 358 ranges. Each number is hexadecimal, and a range has its two ends.

```text
0080-00A9 00AB-00B1 00B4 00B6-00B8 00BB 00BF 00D7 00F7 02C2-02C5 02D2-02DF 02E5-02EB 02ED 02EF-02FF
0375 037E 0384-0385 0387 03F6 0482 055A-055F 0589-058A 058D-058F 05BE 05C0 05C3 05C6 05F3-05F4
0600-060F 061B-061F 066A-066D 06D4 06DD-06DE 06E9 06FD-06FE 0700-070D 070F 07F6-07F9 07FE-07FF
0830-083E 085E 0888 0890-0891 08E2 0964-0965 0970 09F2-09F3 09FA-09FB 09FD 0A76 0AF0-0AF1 0B70
0BF3-0BFA 0C77 0C7F 0C84 0D4F 0D79 0DF4 0E3F 0E4F 0E5A-0E5B 0F01-0F17 0F1A-0F1F 0F34 0F36 0F38
0F3A-0F3D 0F85 0FBE-0FC5 0FC7-0FCC 0FCE-0FDA 104A-104F 109E-109F 10FB 1360-1368 1390-1399 1400
166D-166E 1680 169B-169C 16EB-16ED 1735-1736 17D4-17D6 17D8-17DB 1800-180A 180E 1940 1944-1945
19DE-19FF 1A1E-1A1F 1AA0-1AA6 1AA8-1AAD 1B4E-1B4F 1B5A-1B6A 1B74-1B7F 1BFC-1BFF 1C3B-1C3F 1C7E-1C7F
1CC0-1CC7 1CD3 1FBD 1FBF-1FC1 1FCD-1FCF 1FDD-1FDF 1FED-1FEF 1FFD-1FFE 2000-2064 2066-206F 207A-207E
208A-208E 20A0-20C1 2100-2101 2103-2106 2108-2109 2114 2116-2118 211E-2123 2125 2127 2129 212E
213A-213B 2140-2144 214A-214D 214F 218A-218B 2190-2429 2440-244A 249C-24E9 2500-2775 2794-2B73
2B76-2BFF 2CE5-2CEA 2CF9-2CFC 2CFE-2CFF 2D70 2E00-2E2E 2E30-2E5D 2E80-2E99 2E9B-2EF3 2F00-2FD5
2FF0-3004 3008-3020 3030 3036-3037 303D-303F 309B-309C 30A0 30FB 3190-3191 3196-319F 31C0-31E5 31EF
3200-321E 322A-3247 3250 3260-327F 328A-32B0 32C0-33FF 4DC0-4DFF A490-A4C6 A4FE-A4FF A60D-A60F A673
A67E A6F2-A6F7 A700-A716 A720-A721 A789-A78A A828-A82B A836-A839 A874-A877 A8CE-A8CF A8F8-A8FA A8FC
A92E-A92F A95F A9C1-A9CD A9DE-A9DF AA5C-AA5F AA77-AA79 AADE-AADF AAF0-AAF1 AB5B AB6A-AB6B ABEB FB29
FBB2-FBD2 FD3E-FD4F FD90-FD91 FDC8-FDCF FDFC-FDFF FE10-FE19 FE30-FE52 FE54-FE66 FE68-FE6B FEFF
FF01-FF0F FF1A-FF20 FF3B-FF40 FF5B-FF65 FFE0-FFE6 FFE8-FFEE FFF9-FFFD 10100-10102 10137-1013F
10179-10189 1018C-1018E 10190-1019C 101A0 101D0-101FC 1039F 103D0 1056F 10857 10877-10878 1091F
1093F 10A50-10A58 10A7F 10AC8 10AF0-10AF6 10B39-10B3F 10B99-10B9C 10D6E 10D8E-10D8F 10EAD
10ED0-10ED8 10F55-10F59 10F86-10F89 11047-1104D 110BB-110C1 110CD 11140-11143 11174-11175
111C5-111C8 111CD 111DB 111DD-111DF 11238-1123D 112A9 113D4-113D5 113D7-113D8 1144B-1144F
1145A-1145B 1145D 114C6 115C1-115D7 11641-11643 11660-1166C 116B9 1173C-1173F 1183B 11944-11946
119E2 11A3F-11A46 11A9A-11A9C 11A9E-11AA2 11B00-11B09 11BE1 11C41-11C45 11C70-11C71 11EF7-11EF8
11F43-11F4F 11FD5-11FF1 11FFF 12470-12474 12FF1-12FF2 13430-1343F 16A6E-16A6F 16AF5 16B37-16B3F
16B44-16B45 16D6D-16D6F 16E97-16E9A 16FE2 1BC9C 1BC9F-1BCA3 1CC00-1CCEF 1CCFA-1CCFC 1CD00-1CEB3
1CEBA-1CED0 1CEE0-1CEF0 1CF50-1CFC3 1D000-1D0F5 1D100-1D126 1D129-1D164 1D16A-1D16C 1D173-1D17A
1D183-1D184 1D18C-1D1A9 1D1AE-1D1EA 1D200-1D241 1D245 1D300-1D356 1D6C1 1D6DB 1D6FB 1D715 1D735
1D74F 1D76F 1D789 1D7A9 1D7C3 1D800-1D9FF 1DA37-1DA3A 1DA6D-1DA74 1DA76-1DA83 1DA85-1DA8B 1E14F
1E2FF 1E5FF 1E95E-1E95F 1ECAC 1ECB0 1ED2E 1EEF0-1EEF1 1F000-1F02B 1F030-1F093 1F0A0-1F0AE
1F0B1-1F0BF 1F0C1-1F0CF 1F0D1-1F0F5 1F10D-1F1AD 1F1E6-1F202 1F210-1F23B 1F240-1F248 1F250-1F251
1F260-1F265 1F300-1F6D8 1F6DC-1F6EC 1F6F0-1F6FC 1F700-1F7D9 1F7E0-1F7EB 1F7F0 1F800-1F80B
1F810-1F847 1F850-1F859 1F860-1F887 1F890-1F8AD 1F8B0-1F8BB 1F8C0-1F8C1 1F8D0-1F8D8 1F900-1FA57
1FA60-1FA6D 1FA70-1FA7C 1FA80-1FA8A 1FA8E-1FAC6 1FAC8 1FACD-1FADC 1FADF-1FAEA 1FAEF-1FAF8
1FB00-1FB92 1FB94-1FBEF 1FBFA E0001 E0020-E007F
```

This list is the rule. A later version of Unicode does not change it. An implementation MUST NOT use the categories of a different Unicode version in its place. A change of the list needs a new word rule with a new name.

**CRD-TXT-13.** A backend can use an index for `aavanam/text/v2` under the rules of CRD-TXT-3 for an index. A backend MUST NOT use an index of the words of one word rule for a request with the other rule, unless the two rules give the same words for the payload. They give the same words if the payload has no separator sequence. The store MUST scan a payload that has no index entry for the rule of the request.

**CRD-TXT-9.** If the request has `filter`, the store MUST first find the text matches and the items of CRD-TXT-5 with the rules of CRD-TXT-2 to CRD-TXT-6. It MUST apply the filter only to artifacts with a text match. The filter units of an artifact are the members of the read context of kind `knowledge-unit` (CTX-VIW-1, CTX-OPN-2) whose closure has the artifact (KND-DEP-3, BND-UNT-1). The store MUST check the filter units with DSC-FLT-9 and use DSC-FLT-10 on each unit that passes the check. It MUST use the overlays of the read context (DSC-FLT-2).

1. If at least one filter unit matches, the store MUST keep one item for each text match (CRD-TXT-6).
2. Otherwise, if at least one filter unit has a failed check, the store MUST give one item for the artifact. It MUST use the status and reasons of the first failed check in ascending string order of the logical IDs of the units. It MUST put units with no logical ID after units with a logical ID (LIF-ITM-3). For units with the same logical ID or no logical ID, it MUST use ascending string order of their references. The `refs` of each reason MUST name that unit (DSC-FLT-9).
3. Otherwise, if the artifact has no filter unit, the store MUST give one item with status `unresolved` and reason `no_metadata`. The `refs` of the reason MUST name the artifact.
4. Otherwise, the store MUST give no item for the artifact.

An item of rule 2 or rule 3 MUST have only `status` and `reasons`. The store MUST use the artifact reference to put this item in the order of CRD-ORD-1. The store MUST apply `offset` and `limit` after the filter (CRD-ORD-2). A request without `filter` MUST use CRD-TXT-2 to CRD-TXT-6 without filter checks.

### Order and pages

**CRD-ORD-1.** The items are in ascending string order of `ref`. In one `ref`, the `ok` items are in ascending order of the `start` of their locators. The item of CRD-TXT-5 has no match, so it is the only item of its `ref`. The order does not depend on the backend, on the order of the roots or on the time of the call.

**CRD-ORD-2.** The items start at the position `offset` in this list. If the request has `limit`, the result has `limit` items or fewer. If more items occur after `offset` than `limit`, a declared bound stopped the operation. STS-ENV-3 gives the envelope status. Thus a page that has no `ok` item and a next item has status `failed` and reason `incomplete_result`, and no items (STS-ENV-3 rule 3). To read the next items, a consumer sends the same request with `offset` plus `limit`. The context does not change between the two reads (CTX-OPN-2).

**CRD-ORD-3.** The items of a search depend only on the members and the roots of the read context, the payload bytes and the request. Thus a device context and a writer context under the conditions of BUN-CLS-3 give the same items for the same request. These conditions are the same roots, the same capabilities and an `ok` import of the bundle. A rebuild of an index from the same snapshot does not change the items.

### Serving contexts and Evidence material

**CRD-SRV-1.** Evidence material is a descriptor of kind `source`, `reading`, `excerpt` or `evidence`, and the payload bytes that a payload field of such a descriptor names. The store identifies Evidence material by the kind of the descriptor. It does not compare the bytes of a different member with Evidence material.

**CRD-SRV-2.** A Serving context is a read context on a writer store in which each root is a snapshot whose `collection` has the section `serving` (PUB-SEC-1). By PUB-SEC-3, no member of a Serving context is Evidence material. `read` gives only a member (CRD-READ-2 step 1). Thus in a Serving context, `read` of a reference to Evidence material gives `not_in_context` if the store has it, or `unknown_ref` if not. The store MUST NOT give its descriptor or its bytes.

**CRD-SRV-3.** A device store has no sections (PUB-SEC-1). A device context with the roots of a Serving context has the same members (BUN-CLS-3). Thus it has no member that is Evidence material, and `read` in it gives the outcomes of CRD-SRV-2. This rule uses only the members, so the device store does not need the section of a collection.

**CRD-SRV-4.** A read context with a root in an `evidence` collection is not a Serving context. In such a context, `read` gives Evidence material that is a member (PUB-SEC-5).

**CRD-SRV-5.** CRD-SRV-2 does not apply to bytes that a member of a different kind names. For example, an `artifact` can have the same payload digest as a `reading`. Then a read of the artifact gives these bytes as the bytes of the artifact (KND-OPQ-2), and `search_text` gives matches in them. The producer decides which content goes into a `serving` collection. The store does not inspect the content of a payload or of a JSON value, for example an `ext` value or an overlay value (PUB-SEC-4).

**CRD-SRV-6.** `search_text` MUST NOT give an item for Evidence material in any read context, because no kind of CRD-SRV-1 is a candidate (CRD-TXT-2). Thus a word that occurs only in Evidence material gives no item, also in a context with an `evidence` root. A search item has no payload bytes, and its `snapshots` names only roots of the context.

### Locations, not values

**CRD-LOC-1.** A search item is a location, not a value. It has no payload bytes. A consumer MUST read a value with `read` or `query_data`. A consumer MUST NOT use a search item as a value, or in place of an exact lookup that is not `ok` (STS-SET-2). A text search is not a semantic search (RSV-RSP-2). An empty item list does not state that the words do not occur outside the candidates (STS-ENV-2). The rules of this clause apply to the consumer. A store vector does not test them.
