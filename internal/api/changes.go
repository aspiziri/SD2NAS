package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
)

type changesHandlers struct {
	ops *archiveops.Engine
	log *slog.Logger
}

// MountChanges registers /api/changes/* (MYPR-586): preview, apply and
// revert a change to the archive, and lists each check's actions in its
// findings. Call it before serving.
func (s *Server) MountChanges(ops *archiveops.Engine) {
	h := &changesHandlers{ops: ops, log: s.log}
	s.ops = ops
	s.mux.HandleFunc("POST /api/changes/inspect", h.inspect)
	s.mux.HandleFunc("POST /api/changes/preview", h.preview)
	s.mux.HandleFunc("GET /api/changes/{id}", h.get)
	s.mux.HandleFunc("DELETE /api/changes/{id}", h.discard)
	s.mux.HandleFunc("POST /api/changes/{id}/apply", h.apply)
	s.mux.HandleFunc("POST /api/changes/{id}/revert", h.revert)
}

// fail answers an engine error with a sentence; only unexpected ones are logged.
func (h *changesHandlers) fail(w http.ResponseWriter, what string, err error) {
	// Every answer that isn't a success is logged (MYPR-588: a refused
	// apply used to leave no trace in docker logs).
	if !errors.Is(err, archiveops.ErrBadRequest) && !errors.Is(err, archiveops.ErrNotFound) && !errors.Is(err, archiveops.ErrDisabled) &&
		!errors.Is(err, archiveops.ErrRefused) && !errors.Is(err, archiveops.ErrBusy) {
		h.log.Error("archive change: "+what+" failed", "err", err)
	} else {
		h.log.Warn("archive change: "+what+" refused", "reason", err.Error())
	}
	switch {
	case errors.Is(err, archiveops.ErrDisabled):
		writeJSON(w, http.StatusForbidden, opError{Error: "Changing the archive is off. Turn on “Let SD2NAS change the archive” in Settings.", Code: "changes_off"})
	case errors.Is(err, archiveops.ErrNotFound):
		writeError(w, http.StatusNotFound, "There is no such change.")
	case errors.Is(err, archiveops.ErrBadRequest):
		writeError(w, http.StatusBadRequest, reasonAfter(err, archiveops.ErrBadRequest))
	case errors.Is(err, archiveops.ErrRefused):
		writeJSON(w, http.StatusConflict, opError{Error: reasonAfter(err, archiveops.ErrRefused), Code: "refused"})
	case errors.Is(err, archiveops.ErrBusy):
		writeJSON(w, http.StatusConflict, opError{Error: reasonAfter(err, archiveops.ErrBusy), Code: "busy"})
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// reasonAfter is the sentence after sentinel's text in err, capitalised.
func reasonAfter(err, sentinel error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, sentinel.Error()+": "); i >= 0 {
		msg = msg[i+len(sentinel.Error())+2:]
	}
	r, size := utf8.DecodeRuneInString(msg)
	return string(unicode.ToUpper(r)) + msg[size:]
}

func changesetID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Bad change id.")
		return 0, false
	}
	return id, true
}

func (h *changesHandlers) preview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action    string          `json:"action"`
		FindingID int64           `json:"finding_id"`
		Input     json.RawMessage `json:"input"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Action == "" || body.FindingID <= 0 {
		writeError(w, http.StatusBadRequest, "Name an action and a finding.")
		return
	}
	cs, err := h.ops.Preview(opContext(r), body.Action, body.FindingID, body.Input)
	if err != nil {
		h.fail(w, "preview a change", err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

// inspect answers an action's dialog before a preview (MYPR-588: Shift
// times lists the folder's dated files by camera).
func (h *changesHandlers) inspect(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action    string          `json:"action"`
		FindingID int64           `json:"finding_id"`
		Input     json.RawMessage `json:"input"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Action == "" || body.FindingID <= 0 {
		writeError(w, http.StatusBadRequest, "Name an action and a finding.")
		return
	}
	out, err := h.ops.Inspect(opContext(r), body.Action, body.FindingID, body.Input)
	if err != nil {
		h.fail(w, "inspect a change", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *changesHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := changesetID(w, r)
	if !ok {
		return
	}
	cs, err := h.ops.Changeset(r.Context(), id)
	if err != nil {
		h.fail(w, "read a change", err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

func (h *changesHandlers) discard(w http.ResponseWriter, r *http.Request) {
	id, ok := changesetID(w, r)
	if !ok {
		return
	}
	if err := h.ops.Discard(opContext(r), id); err != nil {
		h.fail(w, "discard a preview", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *changesHandlers) apply(w http.ResponseWriter, r *http.Request) {
	id, ok := changesetID(w, r)
	if !ok {
		return
	}
	h.log.Info("archive change: apply requested", "changeset", id)
	res, err := h.ops.Apply(opContext(r), id)
	if err != nil {
		h.fail(w, "apply a change", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *changesHandlers) revert(w http.ResponseWriter, r *http.Request) {
	id, ok := changesetID(w, r)
	if !ok {
		return
	}
	h.log.Info("archive change: revert requested", "changeset", id)
	res, err := h.ops.Revert(opContext(r), id)
	if err != nil {
		h.fail(w, "revert a change", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
