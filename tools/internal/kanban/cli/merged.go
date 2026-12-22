package cli

import (
	"time"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// mergedWait bounds the git calls land makes to see whether the poller would land a card.
const mergedWait = 2 * time.Second

// settled lands merged cards before a board read (autoland.Check), so list, the summary, and an
// agent's brief never show a merged card still In flight, and returns the snapshot to read: a
// fresh one when anything landed.
func settled(st *store.Store, sn *store.Snapshot) *store.Snapshot {
	if !autoland.Check(st, sn) {
		return sn
	}
	if fresh, err := st.Snapshot(); err == nil {
		return fresh
	}
	return sn
}
