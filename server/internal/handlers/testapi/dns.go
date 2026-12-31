package testapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
)

// TXTRecords holds the DNS records a test declared: a browser test cannot
// publish one, and proving a domain needs one.
type TXTRecords struct {
	mutex  sync.Mutex
	values map[string][]string
}

// Over answers the declared records, and passes every other name on.
func (t *TXTRecords) Over(
	next func(context.Context, string) ([]string, error),
) func(context.Context, string) ([]string, error) {
	return func(ctx context.Context, name string) ([]string, error) {
		t.mutex.Lock()
		values, ok := t.values[name]
		t.mutex.Unlock()

		if ok {
			return values, nil
		}

		return next(ctx, name)
	}
}

// Set declares the TXT record of a name. No value means no record.
// PUT /api/v1/test/dns-txt.
func (t *TXTRecords) Set(writer http.ResponseWriter, req *http.Request) error {
	var record struct {
		Name   string   `json:"name"`
		Values []string `json:"values"`
	}

	if err := json.NewDecoder(req.Body).Decode(&record); err != nil || record.Name == "" {
		http.Error(writer, "name and values are expected", http.StatusBadRequest)

		return nil
	}

	t.mutex.Lock()
	defer t.mutex.Unlock()

	if t.values == nil {
		t.values = map[string][]string{}
	}

	t.values[record.Name] = record.Values

	writer.WriteHeader(http.StatusNoContent)

	return nil
}
