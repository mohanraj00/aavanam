package client_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/client"
)

// The example of docs/how-to/read-from-go.md. A test compares the two texts.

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

func Example() {
	d := open(&testing.T{})
	c := connect(&testing.T{}, d.handler, nil)
	if err := showShelves(context.Background(), c, "2025-06-01"); err != nil {
		fmt.Println(err)
	}
	// Output: book/harbor: Harbor Lights, shelf 4
}
