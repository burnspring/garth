package server

import (
	"context"
	"net/http"
	"regexp"

	"github.com/burnspring/garth/internal/openrouter"
	"github.com/burnspring/garth/internal/store"
)

// ---- OpenRouter: a second model provider beside Bedrock ----
//
// Configured by a key an administrator saves
// on Admin → Models (openrouter_key.go); the environment wins. Its gateway is /openrouter on the
// pod listener, metered by the same hooks as Bedrock's; its models are added
// on Admin → Models like Bedrock's, with provider "OpenRouter".

// Model providers as the models table names them, and as Pi names them.
const (
	ProviderBedrock    = "Amazon Bedrock"
	ProviderOpenRouter = "OpenRouter"
)

// piProvider is the Pi provider id a model is called through.
func piProvider(m store.Model) string {
	if m.Provider == ProviderOpenRouter {
		return "openrouter"
	}
	return "amazon-bedrock"
}

// OpenRouterCatalog is what OpenRouter lists.
type OpenRouterCatalog interface {
	Models(ctx context.Context) ([]openrouter.Model, error)
}

// SetOpenRouter installs a gateway and catalog in place of a saved key's (tests).
func (s *Server) SetOpenRouter(gw http.Handler, cat OpenRouterCatalog) {
	s.orMu.Lock()
	defer s.orMu.Unlock()
	s.orGateway, s.orCatalog = gw, cat
}

// openRouter is the gateway and catalog in use, both nil when it isn't set up.
func (s *Server) openRouter() (http.Handler, OpenRouterCatalog) {
	s.orMu.RLock()
	defer s.orMu.RUnlock()
	return s.orGateway, s.orCatalog
}

// openRouterHandler is the pod listener's /openrouter: whichever gateway is
// in use at the time of the call, so a key saved or removed takes effect on
// the next one.
func (s *Server) openRouterHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw, _ := s.openRouter()
		if gw == nil {
			http.Error(w, `{"error":{"message":"garth: OpenRouter is not set up here; an administrator adds its key on Admin → Models"}}`, http.StatusServiceUnavailable)
			return
		}
		gw.ServeHTTP(w, r)
	})
}

// openRouterModels are the OpenRouter models a person's sessions may switch
// to, for Pi's models.json: the gateway still checks each call.
func (s *Server) openRouterModels(ctx context.Context, userID int64) []piModel {
	out := []piModel{}
	if gw, _ := s.openRouter(); gw == nil {
		return out
	}
	ms, err := s.store.Models(ctx)
	if err != nil {
		return out
	}
	for _, m := range ms {
		if m.Provider == ProviderOpenRouter && m.Enabled && s.mayUse(ctx, userID, m) {
			out = append(out, piModel{ID: m.ID, Name: m.Label})
		}
	}
	return out
}

// piModel is a models.json entry.
type piModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type openRouterCatalogOut struct {
	// Configured: there is a key, from the environment or Admin → Models.
	Configured bool `json:"configured"`
	Models     []struct {
		openrouter.Model
		Added bool `json:"added"`
	} `json:"models"`
	Error string `json:"error,omitempty"`
}

// openRouterCatalog is GET /api/admin/models/openrouter: what can be added.
func (s *Server) openRouterCatalog(w http.ResponseWriter, r *http.Request, u store.User) {
	_, cat := s.openRouter()
	out := openRouterCatalogOut{Configured: cat != nil}
	out.Models = []struct {
		openrouter.Model
		Added bool `json:"added"`
	}{}
	if cat == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ms, err := cat.Models(r.Context())
	if err != nil {
		out.Error = err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	added := map[string]bool{}
	if have, err := s.store.Models(r.Context()); err == nil {
		for _, m := range have {
			added[m.ID] = true
		}
	}
	for _, m := range ms {
		out.Models = append(out.Models, struct {
			openrouter.Model
			Added bool `json:"added"`
		}{m, added[m.ID]})
	}
	writeJSON(w, http.StatusOK, out)
}

var openRouterID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)

// addOpenRouterModel checks an OpenRouter model being added and fills in its
// name and prices from OpenRouter's list where they weren't given.
func (s *Server) addOpenRouterModel(w http.ResponseWriter, r *http.Request, m *store.Model) bool {
	_, cat := s.openRouter()
	if cat == nil {
		fail(w, http.StatusBadRequest, "OpenRouter is not set up here; add its key first")
		return false
	}
	if !openRouterID.MatchString(m.ID) {
		fail(w, http.StatusBadRequest, "an OpenRouter model id looks like vendor/model or vendor/model:free")
		return false
	}
	ms, err := cat.Models(r.Context())
	if err != nil {
		fail(w, http.StatusBadGateway, "couldn't read OpenRouter's models: "+err.Error())
		return false
	}
	for _, o := range ms {
		if o.ID != m.ID {
			continue
		}
		if m.Label == "" {
			m.Label = o.Name
		}
		if m.InputPerMTok == 0 && m.OutputPerMTok == 0 && m.CacheReadPerMTok == 0 && m.CacheWritePerMTok == 0 {
			m.InputPerMTok, m.OutputPerMTok, m.CacheReadPerMTok, m.CacheWritePerMTok = o.InputPerMTok, o.OutputPerMTok, o.CacheReadPerMTok, o.CacheWritePerMTok
		}
		if m.Label == "" {
			m.Label = m.ID
		}
		return true
	}
	fail(w, http.StatusBadRequest, "OpenRouter doesn't list "+m.ID)
	return false
}
