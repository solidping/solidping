// Package output provides output formatting utilities for CLI commands.
package output

import (
	"encoding/json"
	"io"
)

// JSON output keys used in CLI responses.
const (
	keyError   = "error"
	keyMessage = "message"
	keySuccess = "success"
)

// JSONOutputter outputs data in JSON format.
type JSONOutputter struct {
	writer io.Writer
}

// NewJSONOutputter creates a new JSON outputter.
func NewJSONOutputter(writer io.Writer) *JSONOutputter {
	return &JSONOutputter{writer: writer}
}

// Print outputs data as JSON.
func (o *JSONOutputter) Print(data interface{}) error {
	encoder := json.NewEncoder(o.writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(data)
}

// PrintError outputs an error as JSON.
func (o *JSONOutputter) PrintError(err error) error {
	return o.Print(map[string]interface{}{
		keyError: map[string]string{
			keyMessage: err.Error(),
		},
	})
}

// Success prints a success message as JSON.
func (o *JSONOutputter) Success(message string) error {
	return o.Print(map[string]interface{}{
		keySuccess: true,
		keyMessage: message,
	})
}
