package app

import (
	"slices"
	"time"

	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/persistent"
	"github.com/viktordanov/uah/internal/session"
)

// persistentModes are the session's models' persistent mode, from the
// provider's catalog (models.Manager.Persistent), adapted to uah's tools.
type persistentModes struct {
	catalog  *models.Manager
	provider string
}

// PersistentModes gives a session the provider's models' persistent mode.
func PersistentModes(catalog *models.Manager, provider string) session.PersistentModes {
	return persistentModes{catalog: catalog, provider: provider}
}

func (p persistentModes) Mode(model string) (persistent.Mode, bool) {
	m, ok := p.catalog.Persistent(p.provider, model)
	if !ok {
		return persistent.Mode{}, false
	}
	var budget *persistent.Budget
	if b := m.Budget; b != nil {
		budget = &persistent.Budget{
			Instructions: b.Instructions, DeadlineTemplate: b.DeadlineTemplate,
			Duration: time.Duration(b.BudgetSeconds) * time.Second, Refresh: time.Duration(b.RefreshSeconds) * time.Second,
		}
	}

	return persistent.Adapt(m.Instructions, budget), true
}

// Fallback is the model's default effort from its catalog entry in the
// session's list (models.Manager.Loaded), as Codex falls back from
// persistent, else DefaultEffort.
func (p persistentModes) Fallback(model string) string {
	m, ok := models.Describing(p.catalog.Loaded(p.provider), model).Metadata(model)
	if ok && slices.Contains(session.Efforts, m.DefaultEffort) {
		return m.DefaultEffort
	}

	return DefaultEffort
}
