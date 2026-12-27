package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/indexer"
)

type archiveHandlers struct {
	idx *indexer.Service
	log *slog.Logger
}

// MountArchive registers /api/archive/* and the indexer.progress event, and
// makes Close close idx. Call it before serving.
func (s *Server) MountArchive(idx *indexer.Service) {
	h := &archiveHandlers{idx: idx, log: s.log}
	s.mux.HandleFunc("GET /api/archive/stats", h.stats)
	s.mux.HandleFunc("POST /api/archive/rescan", h.rescan)
	s.mux.HandleFunc("POST /api/archive/pause", h.pause)
	s.mux.HandleFunc("POST /api/archive/resume", h.resume)
	s.mux.HandleFunc("GET /api/archive/changed", h.changed)
	s.mux.HandleFunc("GET /api/archive/folders", h.folders)
	s.mux.HandleFunc("POST /api/archive/changed/accept", h.accept)
	s.mux.HandleFunc("POST /api/archive/empty/confirm", h.confirmEmpty)
	s.mux.HandleFunc("POST /api/archive/missing/ignore", h.ignore)
	s.mux.HandleFunc("POST /api/archive/missing/unignore", h.unignore)
	// The snapshot runs outside the hub's lock, and the OnChange callback
	// (which runs under the indexer's lock) only publishes.
	s.hub.AddSnapshot(func() (string, any, error) { return EventIndexerProgress, idx.Status(), nil })
	idx.OnChange(func(st indexer.Status) {
		if err := s.hub.Publish(EventIndexerProgress, st); err != nil {
			s.log.Error("publish indexer.progress", "err", err)
		}
	})
	s.closers = append(s.closers, idx.Close)
}

// fail answers an indexer error: 503 after shutdown, 409 when no scan runs,
// else a logged 500.
func (h *archiveHandlers) fail(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, indexer.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, "SD2NAS is shutting down")
	case errors.Is(err, indexer.ErrNotRunning):
		writeJSON(w, http.StatusConflict, opError{Error: "No scan is running.", Code: "not_running"})
	default:
		h.log.Error(what, "err", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (h *archiveHandlers) stats(w http.ResponseWriter, r *http.Request) {
	st, err := h.idx.Stats(r.Context())
	if err != nil {
		h.fail(w, "archive stats", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *archiveHandlers) rescan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Full bool `json:"full"`
	}
	empty := r.ContentLength == 0
	if !empty {
		br := bufio.NewReader(http.MaxBytesReader(w, r.Body, smallBody))
		if _, err := br.Peek(1); errors.Is(err, io.EOF) {
			empty = true
		} else {
			r.Body = io.NopCloser(br)
		}
	}
	if !empty {
		if err := decodeBody(w, r, &body, smallBody); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": h.idx.StartRescan(body.Full)})
}

func (h *archiveHandlers) pause(w http.ResponseWriter, r *http.Request) {
	st, err := h.idx.Pause()
	if err != nil {
		h.fail(w, "pause archive scan", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *archiveHandlers) resume(w http.ResponseWriter, r *http.Request) {
	st, err := h.idx.Resume()
	if err != nil {
		h.fail(w, "resume archive scan", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *archiveHandlers) changed(w http.ResponseWriter, r *http.Request) {
	cl, err := h.idx.Changes(r.Context())
	if err != nil {
		h.fail(w, "list archive changes", err)
		return
	}
	writeJSON(w, http.StatusOK, cl)
}

// folders lists the archive folders for the promote dialog's picker:
// ?depth=N (default 1) levels below Archive/, sorted by name.
func (h *archiveHandlers) folders(w http.ResponseWriter, r *http.Request) {
	depth := 1
	if q := r.URL.Query().Get("depth"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > catalog.MaxFolderDepth {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("depth must be a whole number from 1 to %d.", catalog.MaxFolderDepth))
			return
		}
		depth = n
	}
	ff, err := h.idx.Folders(r.Context(), depth)
	if err != nil {
		h.fail(w, "list archive folders", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": ff})
}

func (h *archiveHandlers) accept(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UpTo json.RawMessage `json:"upTo"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	upTo, err := strconv.ParseInt(string(body.UpTo), 10, 64)
	if len(body.UpTo) == 0 || err != nil || upTo < 1 {
		writeError(w, http.StatusBadRequest, "upTo must be a positive whole number.")
		return
	}
	n, err := h.idx.Accept(opContext(r), upTo)
	if err != nil {
		h.fail(w, "accept archive changes", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"accepted": n})
}

// confirmEmpty takes the owner's word that the files of an empty folder are
// gone: {"folder": "Archive/2019"} in, 202 out, and a scan starts that marks
// them missing if the folder is still empty.
func (h *archiveHandlers) confirmEmpty(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch err := h.idx.ConfirmEmpty(body.Folder); {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
	case errors.Is(err, indexer.ErrNotEmpty):
		writeJSON(w, http.StatusConflict, opError{Error: "That folder is no longer listed as empty. Reload the page.", Code: "wrong_state"})
	case errors.Is(err, indexer.ErrRunning):
		writeJSON(w, http.StatusConflict, opError{Error: "A scan is running. Try again when it finishes.", Code: "scan_running"})
	default:
		h.fail(w, "confirm an empty archive folder", err)
	}
}

func (h *archiveHandlers) ignore(w http.ResponseWriter, r *http.Request) {
	h.setIgnored(w, r, "ignore missing file", "That file is no longer missing. Reload the page.", h.idx.Ignore)
}

func (h *archiveHandlers) unignore(w http.ResponseWriter, r *http.Request) {
	h.setIgnored(w, r, "un-ignore missing file", "That file is no longer ignored. Reload the page.", h.idx.Unignore)
}

// setIgnored answers ignore and unignore: {"sha256": "<hex>"} in, 204 out.
// An asset no longer in the state the button was for is a 409.
func (h *archiveHandlers) setIgnored(w http.ResponseWriter, r *http.Request, what, moved string, set func(context.Context, string) error) {
	var body struct {
		SHA256 string `json:"sha256"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	err := set(opContext(r), body.SHA256)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, catalog.ErrBadHash):
		writeError(w, http.StatusBadRequest, "sha256 must be 64 lowercase hex digits.")
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, http.StatusNotFound, "That file is no longer in the index.")
	case errors.Is(err, catalog.ErrWrongState):
		writeJSON(w, http.StatusConflict, opError{Error: moved, Code: "wrong_state"})
	default:
		h.fail(w, what, err)
	}
}
