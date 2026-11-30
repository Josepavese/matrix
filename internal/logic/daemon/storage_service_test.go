package daemon

import (
	"errors"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/runtimebroker"
)

type inspectableStorage struct {
	*memstore.Storage
}

func (s *inspectableStorage) InspectRawEncryption() (int, int, error) {
	return 3, 1, nil
}

func TestStorageServiceRequiresTokenAndPreservesRawValues(t *testing.T) {
	store := memstore.New()
	service := NewStorageService(store, "runtime-secret")
	reply := runtimebroker.StorageReply{}
	if err := service.Set(&runtimebroker.StorageArgs{Key: "agent.a", Value: []byte(`{"active":true}`)}, &reply); !errors.Is(err, ErrInvalidBrokerToken) {
		t.Fatalf("expected token rejection, got %v", err)
	}
	args := &runtimebroker.StorageArgs{Key: "agent.a", Value: []byte(`{"active":true}`), Token: "runtime-secret"}
	if err := service.Set(args, &reply); err != nil {
		t.Fatal(err)
	}
	if err := service.Get(&runtimebroker.StorageArgs{Key: "agent.a", Token: "runtime-secret"}, &reply); err != nil {
		t.Fatal(err)
	}
	if string(reply.Value) != `{"active":true}` {
		t.Fatalf("raw value changed: %q", reply.Value)
	}
	if err := service.List(&runtimebroker.StorageArgs{Prefix: "agent.", Token: "runtime-secret"}, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Keys) != 1 || reply.Keys[0] != "agent.a" {
		t.Fatalf("unexpected keys: %v", reply.Keys)
	}
}

func TestStorageServiceReportsRawEncryptionCounts(t *testing.T) {
	service := NewStorageService(&inspectableStorage{Storage: memstore.New()}, "runtime-secret")
	reply := runtimebroker.StorageReply{}
	err := service.InspectRawEncryption(&runtimebroker.StorageArgs{Token: "runtime-secret"}, &reply)
	if err != nil {
		t.Fatal(err)
	}
	if reply.EncryptedKeys != 3 || reply.PlaintextKeys != 1 {
		t.Fatalf("unexpected encryption counts: %+v", reply)
	}
}

func TestStorageServiceSetBatchRequiresTokenBeforeWriting(t *testing.T) {
	store := memstore.New()
	service := NewStorageService(store, "runtime-secret")
	args := &runtimebroker.StorageArgs{Values: map[string][]byte{"agent.a": []byte("config"), "agent.b": []byte("metadata")}}
	reply := &runtimebroker.StorageReply{}
	if err := service.SetBatch(args, reply); !errors.Is(err, ErrInvalidBrokerToken) {
		t.Fatalf("expected token rejection, got %v", err)
	}
	if keys, err := store.List("agent."); err != nil || len(keys) != 0 {
		t.Fatalf("refused transaction wrote keys %v, %v", keys, err)
	}
	args.Token = "runtime-secret"
	if err := service.SetBatch(args, reply); err != nil {
		t.Fatal(err)
	}
	for key, want := range args.Values {
		if got, err := store.Get(key); err != nil || string(got) != string(want) {
			t.Fatalf("committed %s = %q, %v", key, got, err)
		}
	}
}
