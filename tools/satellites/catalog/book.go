// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/tools/satellites/model"
)

// Book is the catalogue as the team keeps it: the built-in entries, unless
// someone edited one (then theirs is kept), and the satellites they added.
type Book struct {
	DB *gorm.DB

	mu   sync.RWMutex
	sats []Satellite
}

// Load brings the built-in entries up to date and reads the catalogue.
func (b *Book) Load() error {
	var rows []model.Entry
	if err := b.DB.Find(&rows).Error; err != nil {
		return fmt.Errorf("load catalogue: %w", err)
	}
	stored := map[int]Satellite{}
	for _, r := range rows {
		var s Satellite
		if json.Unmarshal(r.Data, &s) == nil {
			stored[r.Norad] = s
		}
	}
	for _, s := range Builtin {
		if old, ok := stored[s.Norad]; ok && old.Edited {
			continue
		}
		s.Builtin = true
		if err := b.save(s, ""); err != nil {
			return err
		}
		stored[s.Norad] = s
	}
	b.set(stored)
	return nil
}

func (b *Book) set(m map[int]Satellite) {
	out := make([]Satellite, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return groupOrder(out[i].Group) < groupOrder(out[j].Group)
		}
		return out[i].Name < out[j].Name
	})
	b.mu.Lock()
	b.sats = out
	b.mu.Unlock()
}

func groupOrder(g string) int {
	for i, x := range Groups {
		if x.ID == g {
			return i
		}
	}
	return len(Groups)
}

func (b *Book) save(s Satellite, by string) error {
	e := model.Entry{Norad: s.Norad, Data: model.Marshal(s), UpdatedAt: time.Now(), UpdatedBy: by}
	return b.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&e).Error
}

// All is the whole catalogue.
func (b *Book) All() []Satellite {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]Satellite(nil), b.sats...)
}

// Get returns one satellite.
func (b *Book) Get(norad int) (Satellite, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, s := range b.sats {
		if s.Norad == norad {
			return s, true
		}
	}
	return Satellite{}, false
}

// Put adds or changes a satellite.
func (b *Book) Put(s Satellite, by string) error {
	if err := s.Check(); err != nil {
		return err
	}
	old, exists := b.Get(s.Norad)
	s.Builtin = exists && old.Builtin
	s.Edited = s.Builtin
	if err := b.save(s, by); err != nil {
		return err
	}
	return b.reload()
}

// Reset gives a built-in satellite back its built-in entry, and removes an added one.
func (b *Book) Reset(norad int) error {
	for _, s := range Builtin {
		if s.Norad == norad {
			s.Builtin = true
			if err := b.save(s, ""); err != nil {
				return err
			}
			return b.reload()
		}
	}
	if err := b.DB.Delete(&model.Entry{}, norad).Error; err != nil {
		return err
	}
	return b.reload()
}

func (b *Book) reload() error {
	var rows []model.Entry
	if err := b.DB.Find(&rows).Error; err != nil {
		return err
	}
	m := map[int]Satellite{}
	for _, r := range rows {
		var s Satellite
		if json.Unmarshal(r.Data, &s) == nil {
			m[r.Norad] = s
		}
	}
	b.set(m)
	return nil
}
