package core

// 网络隐私 (Network privacy): the switches of the connections Godwit makes by
// itself (Settings.ModelCatalog, PluginRegistry, Gravatar, Favicons, BIMI;
// UpdateChecks is the app's), kept in memory so a background loop or an
// avatar reads no database (docs/adr/0049-network-privacy-switches.md).

import (
	"context"
)

// netSwitches are the saved switches of 网络隐私 the backend acts on.
type netSwitches struct {
	catalog, registry, gravatar, favicons, bimi bool
}

func (s *Service) setNetSwitches(st Settings) {
	s.switches.Store(&netSwitches{catalog: st.ModelCatalog, registry: st.PluginRegistry,
		gravatar: st.Gravatar, favicons: st.Favicons, bimi: st.BIMI})
}

// netOn is the switches in effect: the saved ones (loadNetSwitches, at New).
func (s *Service) netOn() netSwitches {
	if p := s.switches.Load(); p != nil {
		return *p
	}
	d := defaultSettings()
	return netSwitches{catalog: d.ModelCatalog, registry: d.PluginRegistry, gravatar: d.Gravatar, favicons: d.Favicons, bimi: d.BIMI}
}

// loadNetSwitches reads the saved switches (at New).
func (s *Service) loadNetSwitches(ctx context.Context) error {
	st, err := s.storedSettings(ctx)
	if err != nil {
		return err
	}
	s.setNetSwitches(st)
	return nil
}

// netSwitched acts on switches st turned on since stored: what was skipped
// while they were off is fetched now, not at the next round (a day away for
// the registry). Turning one off needs nothing: each fetch reads netOn.
func (s *Service) netSwitched(stored, st Settings) {
	if st.ModelCatalog && !stored.ModelCatalog && s.opts.ModelsDev != "" && s.catalogAge() >= catalogStale {
		s.fetchCatalogInBackground()
	}
	if st.PluginRegistry && !stored.PluginRegistry && s.opts.Registry != nil {
		if ctx, end, err := s.begin(context.Background(), 0); err == nil {
			go func() {
				defer end()
				s.RefreshPluginRegistry(ctx) // a failure shows as RegistryView.Stale
			}()
		}
	}
}
