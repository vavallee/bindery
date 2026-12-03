package api

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// rootFolderStatMessage is the fixed text for a root folder path that could not
// be stat'ed, one per cause class: a missing path (often a volume that is not
// mounted into the container), a path Bindery may not read (a UID or mode
// mismatch), a parent that is a file, and anything else.
func rootFolderStatMessage(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "path does not exist; check the path, and that the volume is mounted into the container"
	case errors.Is(err, fs.ErrPermission):
		return "path is not readable by Bindery; check the folder's owner and permissions"
	case errors.Is(err, syscall.ENOTDIR):
		return "path is not valid: a parent of it is a file, not a folder"
	default:
		return "path is not accessible"
	}
}

type RootFolderHandler struct {
	folders *db.RootFolderRepo
}

func NewRootFolderHandler(folders *db.RootFolderRepo) *RootFolderHandler {
	return &RootFolderHandler{folders: folders}
}

func (h *RootFolderHandler) List(w http.ResponseWriter, r *http.Request) {
	folders, err := h.folders.List(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if folders == nil {
		folders = []models.RootFolder{}
	}
	// Refresh free-space figures on every list call so the UI always sees current disk state.
	for i := range folders {
		if free, err := freeSpace(folders[i].Path); err == nil {
			folders[i].FreeSpace = free
			_ = h.folders.UpdateFreeSpace(r.Context(), folders[i].ID, free)
		}
	}
	writeJSON(w, http.StatusOK, folders)
}

func (h *RootFolderHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path required"})
		return
	}
	if !filepath.IsAbs(req.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path must be " + absolutePathWanted(runtime.GOOS)})
		return
	}

	info, err := os.Stat(req.Path)
	if err != nil {
		// The os error carries the submitted path and the errno, so it stays
		// in the log. The cause class is what the operator needs to fix a bad
		// mount or a permissions problem, and each class has a fixed message.
		slog.Warn("root folder: path not accessible", "path", req.Path, "error", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": rootFolderStatMessage(err)})
		return
	}
	if !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is not a directory"})
		return
	}

	folder, err := h.folders.Create(r.Context(), req.Path)
	if err != nil {
		writeServerError(w, r, err)
		return
	}

	if free, err := freeSpace(folder.Path); err == nil {
		folder.FreeSpace = free
		_ = h.folders.UpdateFreeSpace(r.Context(), folder.ID, free)
	}

	writeJSON(w, http.StatusCreated, folder)
}

func (h *RootFolderHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	// Tier-1 cross-user IDOR guard (D1). Pre-fetch so non-owners cannot
	// delete a root folder belonging to a different user, and cannot
	// distinguish "exists but not mine" from "does not exist".
	existing, err := h.folders.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if existing == nil || !auth.CheckOwnership(r.Context(), existing.OwnerUserID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "root folder not found"})
		return
	}
	if err := h.folders.Delete(r.Context(), id); err != nil {
		writeServerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// freeSpace returns the available bytes on the filesystem hosting path.
func freeSpace(path string) (int64, error) {
	return statFreeSpace(path)
}
