package hook

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

// dropForeignMission removes the mission and delegation IDs from e when the
// repository that p describes holds no contract for the mission. They come
// from the environment or the session's binding, both of which follow a
// session into other repositories.
func dropForeignMission(e *auditEntry, p layout.Policy) {
	if e.ContractID == "" {
		return
	}
	store := filepath.Dir(filepath.Dir(p.RecordRoot()))
	held, err := mission.HoldsContract(store, e.ContractID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ethos: audit-log: %v; the line carries no mission ID\n", err)
	}
	if !held {
		e.ContractID, e.DelegationID, e.ParentDelegation = "", "", ""
	}
}
