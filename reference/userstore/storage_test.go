package userstore

import (
	"testing"

	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

func TestUserStorage(t *testing.T) {
	storagetest.User(t, func(t *testing.T) storagetest.UserBacking {
		_, f, _ := create(t)
		return f
	})
}
