package hub

import (
	"fmt"

	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// SixtaCollection is a finished sixta_collect item: the database and read the
// hub asked for, and what the agent collected.
type SixtaCollection struct {
	// DatabaseID is environment/namespace.name.
	DatabaseID string
	Read       sixtainputs.Read
	Inputs     *sixtainputs.Inputs
}

// QueueSixtaCollect asks the database's environment for the inputs of one read.
// id is environment/namespace.name. The same read of the same database is
// queued once while it is outstanding.
func (s *Service) QueueSixtaCollect(id string, read sixtainputs.Read) error {
	environment, namespace, name, err := SplitID(id)
	if err != nil {
		return err
	}
	if !read.Valid() {
		return fmt.Errorf("sixta read %q is not one of health, digest or diagnose", read)
	}

	return wrapPersist(s.work.Push(environment, Work{Kind: WorkSixtaCollect, Database: namespace + "." + name, Read: read}))
}

// SixtaCollections turns the results of a beat into the collections they answer.
// The queue, not the agent, says which database and read a result is for, so it
// has to be called before the beat's results are acknowledged: an item leaves
// the queue then. A result that failed, carries no inputs, answers an item that
// is not a collection or one this environment was never asked, or collected
// another read than the one asked for, is left out. An item is taken once, however
// many results arrive for it in one beat.
func (s *Service) SixtaCollections(environment string, results []WorkResult) []SixtaCollection {
	var out []SixtaCollection
	taken := map[string]struct{}{}
	for _, result := range results {
		if result.Inputs == nil || result.Error != "" {
			continue
		}
		if _, again := taken[result.ID]; again {
			continue
		}
		taken[result.ID] = struct{}{}
		item, found := s.work.Lookup(environment, result.ID)
		if !found || item.Kind != WorkSixtaCollect || item.Read != result.Inputs.Read {
			continue
		}
		databaseID := environment + "/" + item.Database
		if item.Read == sixtainputs.ReadDiagnose {
			s.withSymptom(databaseID, result.Inputs)
		}
		result.Inputs.Sizing = s.sixtaSizing(environment, item.Database)
		out = append(out, SixtaCollection{DatabaseID: databaseID, Read: item.Read, Inputs: result.Inputs})
	}

	return out
}

// sixtaSizing is what the last heartbeat said the database is sized at, where
// database is namespace.name. A database that beat does not list has none.
func (s *Service) sixtaSizing(environment, database string) sixtainputs.Sizing {
	for _, inst := range s.LastInstances(environment) {
		if inst.Namespace+"."+inst.Name == database || inst.ID == environment+"/"+database {
			return sixtainputs.Sizing{Members: inst.Sizing.Members, CPUCores: inst.Sizing.CPUCores, MemoryGB: inst.Sizing.MemoryGB}
		}
	}

	return sixtainputs.Sizing{}
}
