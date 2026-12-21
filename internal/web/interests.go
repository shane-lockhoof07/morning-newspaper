package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/store"
)

// interestRow is one interest as the Interests tab shows and edits it.
type interestRow struct {
	store.Source
	Weight float64
	// What the form holds: the saved values, or what was typed when saving
	// them failed.
	EditName, Description, Query, Region, Reach string
	Open                                        bool
}

// sectionRow is a section that isn't an interest: a subject given to a feed
// in Sources, or an amount left over with nothing bringing news in.
type sectionRow struct {
	store.Topic
	From []string // the sources that print in it
}

// loadInterests fills the Interests tab.
func (s *Server) loadInterests(ctx context.Context, u *store.User, d *settingsData) error {
	all, err := s.Store.Sources(ctx, u.ID)
	if err != nil {
		return err
	}
	topics, err := s.Store.Topics(ctx, u.ID)
	if err != nil {
		return err
	}
	byName := map[string]store.Topic{}
	for _, t := range topics {
		byName[strings.ToLower(t.Name)] = t
	}
	taken := map[string]bool{}
	for _, src := range all {
		if !src.IsInterest() {
			continue
		}
		key := strings.ToLower(src.Name)
		taken[key] = true
		row := interestRow{Source: src, Weight: 1, EditName: src.Name, Description: src.Config["description"],
			Query: src.Config["query"], Region: src.Config["region"], Reach: src.Config["reach"]}
		if t, ok := byName[key]; ok {
			row.Weight = t.Weight
		}
		if row.Query == src.Name {
			row.Query = "" // the default: it should follow a new name
		}
		if f := d.Form; f["edit"] == strconv.FormatInt(src.ID, 10) {
			row.Open, row.EditName, row.Description, row.Query, row.Region = true, f["name"], f["description"], f["query"], f["region"]
			row.Reach = f["reach"]
			if w, err := strconv.ParseFloat(f["weight"], 64); err == nil {
				row.Weight = w
			}
		}
		d.Interests = append(d.Interests, row)
	}
	at := map[string]int{} // where a section is in d.Sections
	for _, src := range all {
		if src.IsInterest() || (src.Kind != "rss" && src.Kind != "search") {
			continue
		}
		name := src.Config["topic"]
		if name == "" {
			name = edition.GeneralTopic
		}
		key := strings.ToLower(name)
		if taken[key] {
			continue // prints in that interest's section
		}
		i, ok := at[key]
		if !ok {
			t, saved := byName[key]
			if !saved {
				t = store.Topic{Name: name, Weight: 1}
			}
			i = len(d.Sections)
			at[key] = i
			d.Sections = append(d.Sections, sectionRow{Topic: t})
		}
		d.Sections[i].From = append(d.Sections[i].From, src.Name)
	}
	for _, t := range topics {
		key := strings.ToLower(t.Name)
		if _, ok := at[key]; !ok && !taken[key] {
			d.Sections = append(d.Sections, sectionRow{Topic: t})
		}
	}
	if d.Form["kind"] == "search" {
		d.AddForm = d.Form
	}
	if d.Prefs, err = s.Store.Prefs(ctx, u.ID); err != nil {
		return err
	}
	if d.Learned, err = s.Store.Learned(ctx, u.ID); err != nil {
		return err
	}
	sig, err := s.Store.Signals(ctx, u.ID, time.Now().AddDate(0, 0, -180))
	d.Likes, d.Dislikes = edition.TasteFrom(sig, time.Now()).Leanings()
	d.Learning = s.jobs.busy(u.ID)
	return err
}

func (s *Server) saveInterest(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ctx, u, id, f := r.Context(), userFrom(r.Context()), pathID(r), r.PostForm
	before, err := s.Store.SourceByID(ctx, u.ID, id)
	if err == nil {
		err = s.Store.UpdateInterest(ctx, u.ID, id, store.SourceInput{Name: f.Get("name"), Config: map[string]string{
			"query": f.Get("query"), "description": f.Get("description"), "region": f.Get("region"),
			"reach": f.Get("reach")}}, formWeight(r))
	}
	if msg, ok := userError(err); ok {
		form := formValues(r)
		form["edit"] = strconv.FormatInt(id, 10)
		delete(form, "kind")
		s.renderSettings(w, r, "interests", http.StatusBadRequest, msg, form)
		return
	}
	if err == nil {
		// A changed search is run at once, so the list shows whether it works.
		if now, e := s.Store.SourceByID(ctx, u.ID, id); e == nil && now.Enabled &&
			(now.Config["query"] != before.Config["query"] || now.Config["region"] != before.Config["region"] ||
				now.Config["reach"] != before.Config["reach"]) {
			s.check(ctx, u.ID, id)
		}
	}
	s.afterPost(w, r, "interests", "saved", err)
}

// saveGuidance stores what applies to the whole paper. The rest of the
// preferences are left as they are.
func (s *Server) saveGuidance(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := userFrom(r.Context()).ID
	p, err := s.Store.Prefs(r.Context(), id)
	if err == nil {
		p.Profile, p.LearnedNote = r.PostForm.Get("profile"), r.PostForm.Get("learned_note")
		err = s.Store.SavePrefs(r.Context(), id, *p)
	}
	s.afterPost(w, r, "interests", "saved", err)
}

// sourceTab is the settings tab a source is listed on.
func (s *Server) sourceTab(r *http.Request) string {
	if src, err := s.Store.SourceByID(r.Context(), userFrom(r.Context()).ID, pathID(r)); err == nil && src.IsInterest() {
		return "interests"
	}
	return "sources"
}
