package workbench

import (
	"path/filepath"
	"reflect"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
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
//
// Settings the start could not read are not written over: change is then
// refused (preferencesHeld).
func (s *Server) updatePreferences(change func(*Preferences) (bool, error)) (Preferences, error) {
	return s.changePreferences(change, false)
}

// settlePreferences is updatePreferences for what Cage itself sets, and for
// the current project: with a workbench.json this run may not write, the
// change holds until Cage closes instead of being refused. So it does when
// the save fails, as while another program has the file open: a start of the
// environment does not end over it, and the next save writes the change too.
func (s *Server) settlePreferences(change func(*Preferences) (bool, error)) (Preferences, error) {
	return s.changePreferences(change, true)
}

func (s *Server) changePreferences(change func(*Preferences) (bool, error), thisRun bool) (Preferences, error) {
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
	held := s.preferencesHeld()
	if held != nil && !thisRun {
		return current, held
	}
	if held == nil {
		if err = writePrivate(filepath.Join(s.profile, "workbench.json"), next); err != nil {
			if !thisRun {
				return current, err
			}
			diagnostics.Log("warn", "settings", "workbench.json was not saved; what changed holds until Cage closes: "+err.Error())
		}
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
