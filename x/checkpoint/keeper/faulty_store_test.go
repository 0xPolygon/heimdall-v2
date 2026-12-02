package keeper_test

import (
	"bytes"
	"context"
	"errors"

	corestore "cosmossdk.io/core/store"
)

var (
	errStoreRead  = errors.New("store read failed")
	errStoreWrite = errors.New("store write failed")
)

// faultyStoreService fails reads or writes of the keys under a prefix, once one is set.
type faultyStoreService struct {
	corestore.KVStoreService
	failReads  []byte
	failWrites []byte
}

func (s *faultyStoreService) OpenKVStore(ctx context.Context) corestore.KVStore {
	return faultyStore{KVStore: s.KVStoreService.OpenKVStore(ctx), service: s}
}

type faultyStore struct {
	corestore.KVStore
	service *faultyStoreService
}

func under(prefix, key []byte) bool {
	return prefix != nil && bytes.HasPrefix(key, prefix)
}

func (s faultyStore) Get(key []byte) ([]byte, error) {
	if under(s.service.failReads, key) {
		return nil, errStoreRead
	}
	return s.KVStore.Get(key)
}

func (s faultyStore) Has(key []byte) (bool, error) {
	if under(s.service.failReads, key) {
		return false, errStoreRead
	}
	return s.KVStore.Has(key)
}

func (s faultyStore) Iterator(start, end []byte) (corestore.Iterator, error) {
	if under(s.service.failReads, start) {
		return nil, errStoreRead
	}
	return s.KVStore.Iterator(start, end)
}

func (s faultyStore) Set(key, value []byte) error {
	if under(s.service.failWrites, key) {
		return errStoreWrite
	}
	return s.KVStore.Set(key, value)
}

func (s faultyStore) Delete(key []byte) error {
	if under(s.service.failWrites, key) {
		return errStoreWrite
	}
	return s.KVStore.Delete(key)
}
