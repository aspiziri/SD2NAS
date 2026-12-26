package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/aspiziri/SD2NAS/internal/archiveops"
	"github.com/aspiziri/SD2NAS/internal/catalog"
	"github.com/aspiziri/SD2NAS/internal/checks"
)

// EventChecksProgress carries the checks Status (M8).
const EventChecksProgress = "checks.progress"

type checksHandlers struct {
	svc *checks.Service
	log *slog.Logger
	srv *Server // its ops (MountChanges) lists each check's actions
}

// MountChecks registers /api/checks/*, /api/quarantine/* and the
// checks.progress event, and makes Close close svc. Call it before serving.
func (s *Server) MountChecks(svc *checks.Service) {
	h := &checksHandlers{svc: svc, log: s.log, srv: s}
	s.mux.HandleFunc("GET /api/checks", h.status)
	s.mux.HandleFunc("POST /api/checks/pause", h.pause)
	s.mux.HandleFunc("POST /api/checks/resume", h.resume)
	s.mux.HandleFunc("PUT /api/checks/{id}", h.settings)
	s.mux.HandleFunc("POST /api/checks/{id}/run", h.run)
	s.mux.HandleFunc("DELETE /api/checks/{id}/run", h.cancel)
	s.mux.HandleFunc("GET /api/checks/{id}/findings", h.findings)
	s.mux.HandleFunc("POST /api/checks/{id}/dismiss", h.dismiss)
	s.mux.HandleFunc("POST /api/checks/{id}/undismiss", h.undismiss)
	s.mux.HandleFunc("POST /api/checks/{id}/quarantine", h.quarantine)
	s.mux.HandleFunc("POST /api/checks/old_names/never", h.never)
	s.mux.HandleFunc("GET /api/checks/old_names/report", h.report)
	s.mux.HandleFunc("GET /api/quarantine", h.list)
	s.mux.HandleFunc("POST /api/quarantine/restore", h.restore)
	s.mux.HandleFunc("POST /api/quarantine/purge/preview", h.purgePreview)
	s.mux.HandleFunc("POST /api/quarantine/purge", h.purge)
	s.mux.HandleFunc("DELETE /api/quarantine/purge", h.stopPurge)
	s.hub.AddSnapshot(func() (string, any, error) { return EventChecksProgress, svc.Status(), nil })
	svc.OnChange(func(st checks.Status) {
		if err := s.hub.Publish(EventChecksProgress, st); err != nil {
			s.log.Error("publish checks.progress", "err", err)
		}
	})
	s.closers = append(s.closers, svc.Close)
}

// fail answers a checks error with a sentence; only unexpected ones are logged.
func (h *checksHandlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, checks.ErrUnknownCheck):
		writeError(w, http.StatusNotFound, "There is no such check.")
	case errors.Is(err, checks.ErrBadRequest):
		writeError(w, http.StatusBadRequest, checkReason(err))
	case errors.Is(err, checks.ErrNotRunning):
		writeJSON(w, http.StatusConflict, opError{Error: "No check is running.", Code: "not_running"})
	case errors.Is(err, checks.ErrNotQueued):
		writeJSON(w, http.StatusConflict, opError{Error: "That check isn't queued or running.", Code: "not_queued"})
	case errors.Is(err, checks.ErrPurging):
		writeJSON(w, http.StatusConflict, opError{Error: "A purge is running already. Wait for it to finish, or stop it.", Code: "purging"})
	case errors.Is(err, checks.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, "SD2NAS is shutting down")
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// The request itself was given up on before its answer came: the
		// review page cancels a load when it starts a newer one (after a
		// change it loads twice, MYPR-611), or SD2NAS is stopping. No one
		// reads this answer, and nothing failed, so it isn't an error. A
		// cancel from anywhere else (the handlers that change things run
		// on a context the request can't cancel) is still one.
		h.log.Debug(what+": canceled", "err", err)
		writeError(w, http.StatusServiceUnavailable, "The request was canceled.")
	default:
		h.log.Error(what, "err", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// checkReason is the sentence after checks.ErrBadRequest's prefix.
func checkReason(err error) string { return reasonAfter(err, checks.ErrBadRequest) }

func (h *checksHandlers) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Status())
}

func (h *checksHandlers) pause(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.Pause()
	if err != nil {
		h.fail(w, r, "pause a check", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *checksHandlers) resume(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.Resume()
	if err != nil {
		h.fail(w, r, "resume a check", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *checksHandlers) settings(w http.ResponseWriter, r *http.Request) {
	var body checks.Settings
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sum, err := h.svc.SetSettings(opContext(r), r.PathValue("id"), body)
	if err != nil {
		h.fail(w, r, "change a check's settings", err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (h *checksHandlers) run(w http.ResponseWriter, r *http.Request) {
	queued, err := h.svc.Run(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, "run a check", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"queued": queued})
}

func (h *checksHandlers) cancel(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Cancel(r.PathValue("id")); err != nil {
		h.fail(w, r, "cancel a check", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *checksHandlers) findings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	state := r.URL.Query().Get("state")
	if state == "" {
		state = catalog.FindingOpen
	}
	st := h.svc.Status() // before the read: a change in between makes the page load again
	ff, total, err := h.svc.Findings(r.Context(), id, state)
	if err != nil {
		h.fail(w, r, "list a check's findings", err)
		return
	}
	sum, err := h.svc.Summary(id)
	if err != nil {
		h.fail(w, r, "list a check's findings", err)
		return
	}
	// The actions the owner may take on these findings; none while the
	// master switch is off, so the page hides their buttons.
	actions := []archiveops.ActionInfo{}
	changes := false
	if ops := h.srv.ops; ops != nil {
		if changes, err = ops.Enabled(r.Context()); err == nil {
			actions, err = ops.Actions(r.Context(), id)
		}
		if err != nil {
			h.fail(w, r, "list a check's findings", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": st.Version, "check": sum, "findings": ff, "total": total,
		"actions": actions, "changes": changes})
}

type idsBody struct {
	IDs []int64 `json:"ids"`
}

func (h *checksHandlers) dismiss(w http.ResponseWriter, r *http.Request) {
	h.setState(w, r, "dismiss findings", h.svc.Dismiss)
}

func (h *checksHandlers) undismiss(w http.ResponseWriter, r *http.Request) {
	h.setState(w, r, "undismiss findings", h.svc.Undismiss)
}

func (h *checksHandlers) setState(w http.ResponseWriter, r *http.Request, what string, set func(ctx context.Context, id string, ids []int64) (int, error)) {
	var body idsBody
	if err := decodeBody(w, r, &body, largeBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	n, err := set(opContext(r), r.PathValue("id"), body.IDs)
	if err != nil {
		h.fail(w, r, what, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"changed": n})
}

// never records, or forgets, the owner's "never rename files in this
// folder" for an Old file names finding (MYPR-587). It changes no file, so
// the master switch doesn't gate it.
func (h *checksHandlers) never(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID    int64 `json:"id"`
		Never bool  `json:"never"`
	}
	if err := decodeBody(w, r, &body, smallBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.ID <= 0 {
		writeError(w, http.StatusBadRequest, "Name a finding.")
		return
	}
	if err := h.svc.SetRenameNever(opContext(r), body.ID, body.Never); err != nil {
		h.fail(w, r, "never rename files", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// report is the Old file names dry run (MYPR-587): JSON {report} for the
// page, or with ?download=1 the text as a file.
func (h *checksHandlers) report(w http.ResponseWriter, r *http.Request) {
	text, err := h.svc.NamesReport(r.Context())
	if err != nil {
		h.fail(w, r, "old file names report", err)
		return
	}
	if r.URL.Query().Get("download") == "" {
		writeJSON(w, http.StatusOK, map[string]string{"report": text})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sd2nas-old-file-names.txt"`)
	if _, err := w.Write([]byte(text)); err != nil {
		h.log.Warn("send the old file names report", "err", err)
	}
}

func (h *checksHandlers) quarantine(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items []checks.Item `json:"items"`
	}
	if err := decodeBody(w, r, &body, largeBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := h.svc.Quarantine(opContext(r), r.PathValue("id"), body.Items)
	if err != nil {
		h.fail(w, r, "quarantine files", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *checksHandlers) list(w http.ResponseWriter, r *http.Request) {
	l, err := h.svc.Quarantined(r.Context())
	if err != nil {
		h.fail(w, r, "list the quarantine", err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (h *checksHandlers) ids(w http.ResponseWriter, r *http.Request) ([]int64, bool) {
	var body idsBody
	if err := decodeBody(w, r, &body, largeBody); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return body.IDs, true
}

func (h *checksHandlers) restore(w http.ResponseWriter, r *http.Request) {
	ids, ok := h.ids(w, r)
	if !ok {
		return
	}
	res, err := h.svc.Restore(opContext(r), ids)
	if err != nil {
		h.fail(w, r, "restore quarantined files", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *checksHandlers) purgePreview(w http.ResponseWriter, r *http.Request) {
	ids, ok := h.ids(w, r)
	if !ok {
		return
	}
	p, err := h.svc.PurgePreview(r.Context(), ids)
	if err != nil {
		h.fail(w, r, "preview a purge", err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *checksHandlers) purge(w http.ResponseWriter, r *http.Request) {
	ids, ok := h.ids(w, r)
	if !ok {
		return
	}
	if err := h.svc.Purge(opContext(r), ids); err != nil {
		h.fail(w, r, "purge quarantined files", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"queued": true})
}

// stopPurge stops the purge before its next file, or takes it off the queue.
func (h *checksHandlers) stopPurge(w http.ResponseWriter, r *http.Request) {
	err := h.svc.Cancel(checks.PurgeJob)
	switch {
	case errors.Is(err, checks.ErrNotQueued):
		writeJSON(w, http.StatusConflict, opError{Error: "No purge is running.", Code: "not_queued"})
	case err != nil:
		h.fail(w, r, "stop a purge", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
