// Package timezone resolves the Server's global presentation and scheduling zone.
package timezone

import (
	"context"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type View struct {
	Name              string `json:"name"`
	System            string `json:"system"`
	UsingSystem       bool   `json:"using_system"`
	BrowserCompatible bool   `json:"browser_compatible"`
}

type Service struct {
	store      *persistence.Store
	once       sync.Once
	system     func() (string, *time.Location, error)
	systemName string
	systemZone *time.Location
	systemErr  error
	overrideMu sync.Mutex
	override   *time.Location
}

func New(store *persistence.Store) *Service { return &Service{store: store, system: SystemLocation} }

// Validate accepts an IANA override, or an empty value to follow this Server's
// installation environment. "Local" is a Go process alias, not a saved zone.
func Validate(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	_, err := loadOverride(value)
	return err
}

func (s *Service) Validate(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	_, err := s.overrideLocation(value)
	return err
}

func loadOverride(value string) (*time.Location, error) {
	if value != "Local" {
		if location, err := time.LoadLocation(value); err == nil {
			return location, nil
		}
	}
	return nil, domain.Invalid("timezone must be an IANA timezone name or empty for the Server system timezone")
}

func (s *Service) overrideLocation(value string) (*time.Location, error) {
	s.overrideMu.Lock()
	defer s.overrideMu.Unlock()
	if s.override != nil && s.override.String() == value {
		return s.override, nil
	}
	zone, err := loadOverride(value)
	if err == nil {
		s.override = zone
	}
	return zone, err
}

func (s *Service) configured(ctx context.Context) (string, error) {
	var preferences domain.Preferences
	if err := s.store.Get(ctx, "preferences", "owner", &preferences); domain.IsMissing(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return strings.TrimSpace(preferences.Timezone), nil
}

func (s *Service) installed() (string, *time.Location, error) {
	// Cache per Server instance, never by mutating time.Local or a process-wide
	// cache. Multiple Servers can have independent saved overrides in tests.
	s.once.Do(func() { s.systemName, s.systemZone, s.systemErr = s.system() })
	return s.systemName, s.systemZone, s.systemErr
}

// NameAndLocation reads the preference once so a context snapshot and its
// timestamp always use the same zone, even during a settings change.
func (s *Service) NameAndLocation(ctx context.Context) (string, *time.Location, error) {
	value, err := s.configured(ctx)
	if err != nil {
		return "", nil, err
	}
	if value != "" {
		location, err := s.overrideLocation(value)
		return value, location, err
	}
	name, system, err := s.installed()
	if err != nil {
		return "", nil, err
	}
	name, _ = systemDisplayName(name, system)
	return name, system, nil
}

// A fully fixed rule is provable from its unbounded zone interval, unlike
// inferring a zone from today's UTC offset.
func systemDisplayName(name string, system *time.Location) (string, bool) {
	at := time.Now().In(system)
	start, end := at.ZoneBounds()
	_, offset := at.Zone()
	if start.IsZero() && end.IsZero() && offset%60 == 0 {
		return fixedSystemZoneName(offset), true
	}
	if name == "" {
		name = "System"
	}
	return name, false
}

func (s *Service) View(ctx context.Context) (View, error) {
	view, _, err := s.ViewAndLocation(ctx)
	return view, err
}

// ViewAndLocation uses the same preference for a response's zone name
// and its timestamps, including when the Server uses a fixed system zone.
func (s *Service) ViewAndLocation(ctx context.Context) (View, *time.Location, error) {
	value, err := s.configured(ctx)
	if err != nil {
		return View{}, nil, err
	}
	loc, err := s.Resolve(value)
	if err != nil {
		return View{}, nil, err
	}
	name, system, err := s.installed()
	if err != nil {
		return View{}, nil, err
	}
	if name == "" {
		name = "System"
	}
	view := View{Name: value, System: name, UsingSystem: value == ""}
	if view.UsingSystem {
		view.Name, view.BrowserCompatible = systemDisplayName(name, system)
		if !view.BrowserCompatible && system.String() == name {
			_, err := time.LoadLocation(name)
			view.BrowserCompatible = err == nil && name != "Local"
		}
	} else {
		view.BrowserCompatible = true // An explicit override passed IANA validation.
	}
	return view, loc, nil
}

func (s *Service) Location(ctx context.Context) (*time.Location, error) {
	value, err := s.configured(ctx)
	if err != nil {
		return nil, err
	}
	return s.Resolve(value)
}

// Resolve also lets callers use an already-read transactional preference,
// keeping schedule claims on the same side of a timezone setting update.
func (s *Service) Resolve(value string) (*time.Location, error) {
	value = strings.TrimSpace(value)
	if value != "" {
		return s.overrideLocation(value)
	}
	_, zone, err := s.installed()
	return zone, err
}
