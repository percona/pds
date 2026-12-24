package hub

import (
	"sync"

	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// sixtaSymptoms holds what the control plane says an alert read is about, for
// each database, until the collection it belongs to comes back. It is memory
// only: a symptom lost to a restart leaves a read that is skipped, not a read
// without one. The zero value is ready to use.
type sixtaSymptoms struct {
	mu   sync.Mutex
	text map[string]string
}

func (s *sixtaSymptoms) set(databaseID, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.text == nil {
		s.text = map[string]string{}
	}
	s.text[databaseID] = text
}

func (s *sixtaSymptoms) take(databaseID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	text, ok := s.text[databaseID]
	delete(s.text, databaseID)

	return text, ok
}

// SetSixtaSymptom records what the next alert read of a database is about. The
// text is built here, from what the control plane already holds, and rides back
// onto the collection as the symptom output, so the agent never sees it. A later
// symptom for the same database replaces an earlier one that no collection has
// claimed.
func (s *Service) SetSixtaSymptom(databaseID, text string) {
	s.symptoms.set(databaseID, text)
}

// withSymptom puts the symptom of a diagnose collection on its inputs. An output
// by that name that the agent sent is dropped first: only the control plane says
// what the alert was.
func (s *Service) withSymptom(databaseID string, in *sixtainputs.Inputs) {
	kept := make([]sixtainputs.Output, 0, len(in.Outputs)+1)
	for _, out := range in.Outputs {
		if out.Name != sixtainputs.OutputSymptom {
			kept = append(kept, out)
		}
	}
	in.Outputs = kept

	if text, ok := s.symptoms.take(databaseID); ok {
		in.Outputs = append(in.Outputs, sixtainputs.Output{Name: sixtainputs.OutputSymptom, Status: sixtainputs.StatusOK, Text: text})
	}
}
