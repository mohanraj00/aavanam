# Read from a server with Go

This page describes the Go package `backend/client`. It is new after release 1.3.0, and it is experimental. The package is not an operation of the contract. It uses these clauses: [document 01](../contracts/01-identities-and-native-mappings.md), IDN-CAN-1 and IDN-CAN-2, [document 03](../contracts/03-statuses-and-reasons.md), STS-SET-2 and STS-ENV-1 to STS-ENV-3, and [document 22](../contracts/22-network-read-binding.md).

## Problem

A library desk server is a Go program. It reads the published catalog from `aavanam-server` over the network read binding. A reference is the digest of a descriptor, and a descriptor has the digest of its payload. A program that does not compare them can use changed bytes as a correct result.

The client compares each descriptor and each payload with its digest before it gives a value.

## Example

The program opens the head of the collection `catalog`, lists the books that apply on a day, and reads each book:

```go
// showShelves lists the books that apply on a day, and reads each one.
func showShelves(ctx context.Context, c *client.Client, day string) error {
	opened, err := c.OpenContext(ctx, client.OpenRequest{Heads: []string{"catalog"}, Life: 5 * time.Minute})
	if err != nil {
		return err
	}
	defer func() { _ = c.CloseContext(ctx, opened.ID) }()

	filter := fmt.Sprintf(`{"ranges":[{"type":"date","match":"contains","lower":"from","upper":"until","value":%q}]}`, day)
	items, err := c.ListItems(ctx, client.ListRequest{Context: opened.ID, Kinds: []string{"artifact"}, Filter: []byte(filter)})
	if err != nil {
		return err // also for `partial`: the list is not complete
	}
	for _, item := range items {
		book, err := c.Read(ctx, opened.ID, item.Ref)
		if errors.Is(err, client.ErrDigestMismatch) {
			return fmt.Errorf("the content of %s changed: %w", item.LogicalID, err)
		}
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s", item.LogicalID, book.Payload)
	}
	return nil
}
```

For the day 2025-06-01, the output is:

```text
book/harbor: Harbor Lights, shelf 4
```

If one byte of the payload changes on the way, `Read` gives a `*client.MismatchError` with the text `digest_mismatch` and no value.

## The transport and the headers

The caller gives the transport. The binding leaves the access control to the deployment, so the caller also gives the authentication headers:

```go
func connectToDesk(token string) *client.Client {
	c, err := client.New(client.Config{
		URL:       "http://localhost",
		Transport: client.UnixTransport("/run/desk/read.sock"),
		Header:    http.Header{"Authorization": {"Bearer " + token}},
		Timeout:   10 * time.Second,
	})
	if err != nil {
		log.Fatal(err)
	}
	return c
}
```

For a server on TCP, set `URL` to its address, for example `http://127.0.0.1:8437`, and omit `Transport`. The client then uses a transport with no proxy. If the token changes during the life of the client, give a `Transport` that adds the header.

`UnixTransport` does not check the folder of the socket. Make sure that no other user can write to the folder.

## The checks

| Check | Error |
|---|---|
| The status of the result is `ok` | `*client.StatusError`, with the status and the reasons of the server |
| The digest of the descriptor is the reference, and the digest of the bytes is the digest of the payload | `*client.MismatchError`. `errors.Is` finds `client.ErrDigestMismatch` |
| The HTTP status is 200. The body is the envelope of the operation and is not larger than `MaxReplyBytes` | `*client.ReplyError` |
| The call ends in `Timeout` | An error that contains `context.DeadlineExceeded` |

- `ListItems` with the status `partial` gives the items and also a `*client.StatusError`. The reason `bounds_reached` tells that more items follow. The reason `items_not_ok` tells that the store cannot tell if an object applies (DSC-FLT-6).
- An item of `ListItems` is a location, not a value (DSC-LOC-1). The listing has no descriptor, so the client cannot check it against a digest. `Read` checks the object.
- `Read` reads all the payload bytes. The client has no selector, because it cannot check a part of a payload against the digest of the payload.
- The client sends each request one time, and it does not follow a redirect.
- `MaxReplyBytes` is 64 MiB by default. The base64 form of a payload is one third larger than its bytes.
- `Timeout` is 60 seconds by default. Set it to a time that is longer than the deadline of the server. Then the server gives `deadline_exceeded` before the client stops.
