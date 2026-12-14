package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"ai-newspaper/internal/updater"
)

// Updater is what Settings › Updates needs; nil when none is set up.
type Updater interface {
	Status(ctx context.Context) (*updater.Status, error)
	Update(ctx context.Context, to string) error
}

// updateView is Settings › Updates.
type updateView struct {
	*updater.Status
	Failed  bool   // the updater didn't answer
	Command string // how to update by hand, if this install has its own way
	Phase   string // what a running update is doing, for people
	Result  string // how the last one ended
	Bad     bool   // it ended badly
	Refresh int    // seconds until the page loads itself again; 0: never
}

var releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func (s *Server) updateView(ctx context.Context) *updateView {
	if s.Updater == nil {
		return &updateView{Command: s.updateCommand("")}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	st, err := s.Updater.Status(ctx)
	if err != nil {
		s.Log.Warn("asking the updater", "err", err)
		return &updateView{Failed: true, Command: s.updateCommand("")}
	}
	v := &updateView{Status: st, Command: s.updateCommand(st.Latest)}
	j := st.Job
	switch {
	case j == nil:
	case j.Running():
		// The page needs no script: the browser loads it again by itself.
		// The paper is away for a few seconds when the images change, so wait
		// until that is surely over.
		v.Refresh = 60
		switch j.Phase {
		case "backing-up":
			v.Phase = "Backing up the database"
		case "changing":
			v.Phase = "Starting the new version"
		case "watching":
			v.Phase, v.Refresh = "Running; watching it for a few minutes to be sure", 20
		case "rolling-back":
			v.Phase = "Something was wrong; putting the old version back"
		default:
			v.Phase = "Waiting to start"
		}
	case j.Outcome == "deployed":
		v.Result = "Updated from " + j.From + " to " + j.To + "."
	case j.Outcome == "rolled-back":
		v.Bad, v.Result = true, "The update to "+j.To+" didn't work, so "+j.From+" was put back."
	case j.Outcome == "rollback-failed":
		v.Bad, v.Result = true, "The update to "+j.To+" didn't work, and putting "+j.From+" back failed too. Look at the Deployment."
	default:
		v.Bad, v.Result = true, "The update to "+j.To+" didn't start. Nothing was changed."
	}
	return v
}

// updateCommand fills in the version. It is shown to be copied, so anything
// that isn't plainly a version stays out of it.
func (s *Server) updateCommand(version string) string {
	if !releaseVersion.MatchString(version) {
		version = "VERSION"
	}
	return strings.ReplaceAll(s.UpdateCommand, "{version}", version)
}

func (s *Server) startUpdate(w http.ResponseWriter, r *http.Request) {
	if s.Updater == nil {
		http.NotFound(w, r)
		return
	}
	to, user := r.PostFormValue("to"), userFrom(r.Context()).ID
	if !releaseVersion.MatchString(to) {
		http.Error(w, "That isn't a version.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	if err := s.Updater.Update(ctx, to); err != nil {
		s.Log.Warn("update not started", "user", user, "to", to, "err", err)
		var no *updater.Refused
		if errors.As(err, &no) {
			s.renderSettings(w, r, "updates", http.StatusConflict, "Not updating: "+no.Msg+".", nil)
			return
		}
		s.renderSettings(w, r, "updates", http.StatusBadGateway, "The updater didn't answer. Details are in the server's log.", nil)
		return
	}
	s.Log.Info("update started", "user", user, "to", to)
	http.Redirect(w, r, s.Base+"/settings/updates", http.StatusSeeOther)
}
