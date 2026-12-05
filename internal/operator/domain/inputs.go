package domain

import (
	"fmt"
	"log/slog"
	"sort"
)

// Inputs are the values a workflow run starts with. They may be sensitive: every way of printing or encoding them
// (fmt, slog, JSON, text) shows the names only. The values leave this type through Value, for the executor alone.
type Inputs struct{ values map[string]string }

func NewInputs(values map[string]string) Inputs {
	copied := make(map[string]string, len(values))
	for k, v := range values {
		copied[k] = v
	}
	return Inputs{values: copied}
}

// Names returns the input names, sorted.
func (in Inputs) Names() []string {
	names := make([]string, 0, len(in.values))
	for name := range in.values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Value returns one value. Only the code that hands the inputs to awf calls it.
func (in Inputs) Value(name string) (string, bool) {
	v, ok := in.values[name]
	return v, ok
}

func (in Inputs) redacted() string { return fmt.Sprintf("inputs%v(values hidden)", in.Names()) }

func (in Inputs) String() string               { return in.redacted() }
func (in Inputs) GoString() string             { return in.redacted() }
func (in Inputs) Format(f fmt.State, _ rune)   { _, _ = fmt.Fprint(f, in.redacted()) }
func (in Inputs) LogValue() slog.Value         { return slog.StringValue(in.redacted()) }
func (in Inputs) MarshalText() ([]byte, error) { return []byte(in.redacted()), nil }
func (in Inputs) MarshalJSON() ([]byte, error) { return []byte(fmt.Sprintf("%q", in.redacted())), nil }
