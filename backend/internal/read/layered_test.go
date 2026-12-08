package read_test

import (
	"context"
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

type countedStorage struct {
	ops.Storage
	count *int
}

func (s countedStorage) Session(ctx context.Context) ops.Session {
	return countedSession{s.Storage.Session(ctx), s.count}
}

type countedSession struct {
	ops.Session
	count *int
}

func (s countedSession) RemovalEpoch() int64 {
	*s.count++
	return s.Session.(ops.RemovalEpoch).RemovalEpoch()
}

func (s countedSession) Context(id string) (ops.ContextRecord, bool) {
	*s.count++
	return s.Session.Context(id)
}

func (s countedSession) Object(ref string) (string, []byte, bool) {
	*s.count++
	return s.Session.Object(ref)
}

func (s countedSession) IsMember(id, ref string) bool {
	*s.count++
	return s.Session.IsMember(id, ref)
}

func (s countedSession) Targets(ref string) []string {
	*s.count++
	return s.Session.Targets(ref)
}

func (s countedSession) Sources(ref string) []string {
	*s.count++
	return s.Session.Sources(ref)
}

func (s countedSession) HasRemoval(ref string) bool {
	*s.count++
	return s.Session.HasRemoval(ref)
}

func (s countedSession) RemovedRefs() []string {
	*s.count++
	return s.Session.RemovedRefs()
}

func (s countedSession) MemberSources(id string, refs []string) map[string][]string {
	*s.count++
	return s.Session.(ops.ContextSourceReader).MemberSources(id, refs)
}

func (s countedSession) RemovalSources(id string, refs []string) map[string][]string {
	*s.count++
	return s.Session.(ops.ContextSourceReader).RemovalSources(id, refs)
}

func TestFirstLayeredReadQueries(t *testing.T) {
	storagetest.LayeredReadQueries(t, func(*testing.T) storagetest.Backing { return memstore.New() },
		func(s storagetest.Backing, read func(ops.Storage)) int {
			count := 0
			read(countedStorage{s, &count})
			return count
		})
}
