package hostbridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// NeedsFeature is why a plugin is not started or installed when it
// contributes something this application does not read, whatever its engines
// range says.
const NeedsFeature = "feature"

// readContributions are the contribution kinds this application reads: the
// JSON names of the fields of Contributes.
var readContributions = func() map[string]bool {
	known := map[string]bool{}
	kind := reflect.TypeFor[Contributes]()
	for i := range kind.NumField() {
		name, _, _ := strings.Cut(kind.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			known[name] = true
		}
	}
	return known
}()

// unreadContributions lists, sorted, the contribution kinds in a contributes
// object that this application does not read. Anything that is not an object
// lists nothing; the strict manifest check reports it.
func unreadContributions(raw json.RawMessage) []string {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var unread []string
	for name := range fields {
		if !readContributions[name] {
			unread = append(unread, name)
		}
	}
	slices.Sort(unread)
	return unread
}

// UnreadFeatureError is a plugin manifest that contributes kinds this
// application does not read.
type UnreadFeatureError struct {
	Kinds []string
}

func (e *UnreadFeatureError) Error() string {
	return "the plugin contributes " + strings.Join(e.Kinds, ", ") + ", which this application does not read"
}

// checkContributions refuses a manifest whose contributes object has kinds
// this application does not read, naming them, before the strict decode would
// refuse it with only the first unknown field.
func checkContributions(data []byte) error {
	var probe struct {
		Contributes json.RawMessage `json:"contributes"`
	}
	if json.Unmarshal(data, &probe) != nil {
		return nil
	}
	if kinds := unreadContributions(probe.Contributes); len(kinds) > 0 {
		return &UnreadFeatureError{Kinds: kinds}
	}
	return nil
}
