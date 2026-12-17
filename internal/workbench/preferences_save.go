package workbench

import (
	"path/filepath"
	"reflect"
)

// updatePreferences is the only way workbench.json changes while the
// workbench runs. Under preferencesSave it reads the preferences in force,
// lets change edit the fields it owns, saves the whole file and makes the
// result the preferences in force. A writer never saves a copy read before
// another writer's save, so neither undoes the other's field.
//
// change runs without s.mu held and must not wait on the guest: whatever
// takes long happens before, and only the fields are set here. It returns
// false to leave the file as it is. The reply is the preferences in force
// afterwards; on a failed save, the ones still in force.
func (s *Server) updatePreferences(change func(*Preferences) (bool, error)) (Preferences, error) {
	s.preferencesSave.Lock()
	defer s.preferencesSave.Unlock()
	s.mu.Lock()
	current := s.preferences
	s.mu.Unlock()
	next := current
	save, err := change(&next)
	if err != nil || !save {
		return current, err
	}
	if err = writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
		return current, err
	}
	s.mu.Lock()
	s.preferences = next
	s.mu.Unlock()
	return next, nil
}

// mergePreferences carries into latest each field proposed changed from base:
// a save built from base keeps what other writers set since then in the
// fields it left alone.
func mergePreferences(latest, base, proposed Preferences) Preferences {
	l := reflect.ValueOf(&latest).Elem()
	b, p := reflect.ValueOf(base), reflect.ValueOf(proposed)
	for i := 0; i < l.NumField(); i++ {
		if !reflect.DeepEqual(b.Field(i).Interface(), p.Field(i).Interface()) {
			l.Field(i).Set(p.Field(i))
		}
	}
	return latest
}
