package memstore

import (
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

func TestUserStorage(t *testing.T) {
	storagetest.User(t, func(*testing.T) storagetest.UserBacking { return NewUser() })
}
