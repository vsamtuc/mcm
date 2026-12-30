// Package secret provides an opaque, process-local cipher double for tests.
package secret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type Fake struct {
	mu     sync.Mutex
	values map[string]json.RawMessage
}

func (f *Fake) Encrypt(_ context.Context, purpose string, value json.RawMessage) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.values == nil {
		f.values = make(map[string]json.RawMessage)
	}
	id := fmt.Sprintf("test:%d", len(f.values)+1)
	f.values[purpose+id] = value
	return id, nil
}
func (f *Fake) Decrypt(_ context.Context, purpose, text string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.values[purpose+text]
	if !ok {
		return nil, errors.New("invalid test ciphertext")
	}
	return value, nil
}
