package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/update"
	"github.com/vedranw/homemail/internal/version"
)

// updateDTO answers GET /api/update: this version, the newest release and
// the updater on the machine, for the admin's Updates dialog.
type updateDTO struct {
	Current string `json:"current"`
	// Check is false with UPDATE_CHECK=false: GitHub is never asked.
	Check     bool        `json:"check"`
	Latest    *releaseDTO `json:"latest"`     // null until GitHub answered
	CheckedAt *time.Time  `json:"checked_at"` // when it did
	// CheckError is why GitHub could not be asked just now, in English.
	CheckError string     `json:"check_error,omitempty"`
	Newer      bool       `json:"newer"` // latest is newer than current
	Updater    updaterDTO `json:"updater"`
}

type releaseDTO struct {
	Version     string    `json:"version"`
	URL         string    `json:"url"`
	PublishedAt time.Time `json:"published_at"`
}

// updaterDTO is the updater on the machine: whether there is one, and what
// it last wrote (see update.Status).
type updaterDTO struct {
	Installed bool       `json:"installed"`
	State     string     `json:"state,omitempty"` // ready, running, done, failed, current
	Step      string     `json:"step,omitempty"`
	Version   string     `json:"version,omitempty"`
	Error     string     `json:"error,omitempty"`
	At        *time.Time `json:"at,omitempty"`
}

// getUpdate answers GET /api/update; with ?fresh=1 GitHub is asked now
// instead of the answer of the last day being used.
func (h *handler) getUpdate(c *gin.Context) {
	current := version.String()
	out := updateDTO{Current: current, Check: h.releases != nil}
	if h.releases != nil {
		r, checked, err := h.releases.Latest(c.Request.Context(), c.Query("fresh") == "1")
		if err != nil {
			h.log.Warn("update check", "err", err)
			out.CheckError = err.Error()
		}
		if !checked.IsZero() {
			out.Latest = &releaseDTO{Version: r.Version, URL: r.URL, PublishedAt: r.Published}
			out.CheckedAt = &checked
			out.Newer = update.Newer(r.Version, current)
		}
	}
	s, err := h.updater.Status()
	switch {
	case errors.Is(err, update.ErrNotInstalled):
	case err != nil:
		h.log.Error("updater status", "err", err)
	default:
		out.Updater = updaterDTO{Installed: true, State: s.State, Step: s.Step, Version: s.Version, Error: s.Error}
		if s.State == update.StateRunning && !s.Running() {
			out.Updater.State = update.StateFailed // it stopped halfway
		}
		if !s.At.IsZero() {
			out.Updater.At = &s.At
		}
	}
	c.JSON(http.StatusOK, out)
}

// startUpdate answers POST /api/update: it asks the updater on the machine
// to install the newest release, and answers 202 at once. HomeMail is
// restarted on the way; GET /api/update says how far it got.
func (h *handler) startUpdate(c *gin.Context) {
	if h.releases != nil {
		r, checked, err := h.releases.Latest(c.Request.Context(), false)
		if err == nil && !checked.IsZero() && !update.Newer(r.Version, version.String()) {
			abortWithCode(c, http.StatusConflict, "up_to_date", "this is the newest release", nil)
			return
		}
	}
	err := h.updater.Request(currentSession(c).Username)
	switch {
	case errors.Is(err, update.ErrNotInstalled):
		abortWithCode(c, http.StatusConflict, "updater_not_installed", "the updater is not installed on this machine", nil)
	case errors.Is(err, update.ErrRunning):
		abortWithCode(c, http.StatusConflict, "update_running", "an update is under way already", nil)
	case err != nil:
		h.internalError(c, "ask for an update", err)
	default:
		h.log.Info("update asked for", "by", currentSession(c).Username)
		c.JSON(http.StatusAccepted, gin.H{"state": "requested"})
	}
}
