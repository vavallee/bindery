package importer

import (
	"sync"

	"github.com/vavallee/bindery/internal/models"
)

// lockManualBook serialises manual imports of the same book (#2935) and
// returns the unlock. A download with no book has nothing to collide on.
func (s *Scanner) lockManualBook(dl *models.Download) func() {
	if dl == nil || dl.BookID == nil {
		return func() {}
	}
	v, _ := s.manualBookLocks.LoadOrStore(*dl.BookID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
