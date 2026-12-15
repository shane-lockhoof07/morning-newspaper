package google

import (
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Event is one calendar entry.
type Event struct {
	ID       string
	Calendar string // the calendar's name, e.g. "Family"
	Title    string
	Location string
	Notes    string
	Start    time.Time
	End      time.Time
	AllDay   bool
	Link     string
	// Whose event it is when it isn't the reader's: an event on a calendar
	// someone shared, that the reader didn't make and isn't invited to.
	// Owner is that person's first name when it can be told; otherwise
	// Shared is true and only the calendar's name is known.
	Owner  string
	Shared bool
}

type person struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName"`
	Self        bool   `json:"self"`
}

type calEvent struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	Location string `json:"location"`
	Desc     string `json:"description"`
	HTMLLink string `json:"htmlLink"`
	Start    struct {
		Date     string `json:"date"`
		DateTime string `json:"dateTime"`
	} `json:"start"`
	End struct {
		Date     string `json:"date"`
		DateTime string `json:"dateTime"`
	} `json:"end"`
	Creator   person `json:"creator"`
	Organizer person `json:"organizer"`
	Attendees []struct {
		Self           bool   `json:"self"`
		ResponseStatus string `json:"responseStatus"`
	} `json:"attendees"`
}

// mine reports whether an event on a calendar that isn't the reader's own
// is still theirs: they made it, organize it, or are invited to it.
func (e calEvent) mine() bool {
	if e.Creator.Self || e.Organizer.Self {
		return true
	}
	for _, at := range e.Attendees {
		if at.Self {
			return true
		}
	}
	return false
}

var rePossessive = regexp.MustCompile(`^\s*(\p{L}[\p{L}-]*)['’]s?(\s|$)`)

// whose names the person an event on someone else's calendar belongs to: the
// calendar's own name if it says ("Keara's Schedule"), then the event's
// creator, then a calendar named by its owner's address. "" when unknown.
func whose(calName string, e calEvent) string {
	if m := rePossessive.FindStringSubmatch(calName); m != nil {
		return m[1]
	}
	// A person, not a calendar: a shared calendar organizes its own events
	// under its name ("Family") and a group.calendar.google.com address.
	for _, p := range []person{e.Creator, e.Organizer} {
		if p.Email == "" || calendarAddress(p.Email) {
			continue
		}
		if m := rePossessive.FindStringSubmatch(p.DisplayName); m != nil {
			return m[1]
		}
		if f := strings.Fields(p.DisplayName); len(f) > 0 && !strings.Contains(f[0], "@") {
			return f[0]
		}
	}
	for _, s := range []string{calName, e.Creator.Email} {
		if at := strings.IndexByte(s, '@'); at > 0 && !calendarAddress(s) {
			local := strings.FieldsFunc(s[:at], func(r rune) bool { return r == '.' || r == '_' || r == '-' || r == '+' })
			if len(local) > 0 && !strings.ContainsAny(local[0], "0123456789") {
				r := []rune(local[0])
				return strings.ToUpper(string(r[0])) + string(r[1:])
			}
		}
	}
	return ""
}

func calendarAddress(email string) bool {
	return strings.HasSuffix(strings.ToLower(email), ".calendar.google.com")
}

// Events lists the events between from and to on every calendar the reader
// shows in Google Calendar, in loc's time, earliest first. Declined
// invitations and cancelled events are left out.
func (a *App) Events(ctx context.Context, access string, from, to time.Time, loc *time.Location) ([]Event, error) {
	var list struct {
		Items []struct {
			ID       string `json:"id"`
			Summary  string `json:"summary"`
			Override string `json:"summaryOverride"`
			Selected bool   `json:"selected"`
			Primary  bool   `json:"primary"`
			Hidden   bool   `json:"hidden"`
		} `json:"items"`
	}
	if err := a.getJSON(ctx, access, a.ep().Calendar+"/users/me/calendarList?minAccessRole=reader&maxResults=50", &list); err != nil {
		return nil, err
	}
	var out []Event
	n := 0
	for _, c := range list.Items {
		if (!c.Selected && !c.Primary) || c.Hidden {
			continue
		}
		if n++; n > 15 {
			break
		}
		name := c.Override
		if name == "" {
			name = c.Summary
		}
		v := url.Values{}
		v.Set("timeMin", from.Format(time.RFC3339))
		v.Set("timeMax", to.Format(time.RFC3339))
		v.Set("singleEvents", "true")
		v.Set("orderBy", "startTime")
		v.Set("maxResults", "100")
		v.Set("timeZone", loc.String())
		var evs struct {
			Items []calEvent `json:"items"`
		}
		if err := a.getJSON(ctx, access, a.ep().Calendar+"/calendars/"+url.PathEscape(c.ID)+"/events?"+v.Encode(), &evs); err != nil {
			return nil, err
		}
		for _, e := range evs.Items {
			if e.Status == "cancelled" || declined(e) {
				continue
			}
			ev := Event{ID: c.ID + "/" + e.ID, Calendar: name, Title: strings.TrimSpace(e.Summary), Location: e.Location,
				Notes: e.Desc, Link: e.HTMLLink}
			if !c.Primary && !e.mine() {
				if ev.Owner = whose(name, e); ev.Owner == "" {
					ev.Shared = true
				}
			}
			if ev.Title == "" {
				ev.Title = "(No title)"
			}
			if e.Start.Date != "" {
				ev.AllDay = true
				ev.Start, _ = time.ParseInLocation("2006-01-02", e.Start.Date, loc)
				ev.End, _ = time.ParseInLocation("2006-01-02", e.End.Date, loc)
			} else {
				ev.Start, _ = time.Parse(time.RFC3339, e.Start.DateTime)
				ev.End, _ = time.Parse(time.RFC3339, e.End.DateTime)
			}
			if ev.Start.IsZero() {
				continue
			}
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AllDay != out[j].AllDay && out[i].Start.Equal(out[j].Start) {
			return out[i].AllDay
		}
		return out[i].Start.Before(out[j].Start)
	})
	return out, nil
}

func declined(e calEvent) bool {
	for _, at := range e.Attendees {
		if at.Self && at.ResponseStatus == "declined" {
			return true
		}
	}
	return false
}

// Mail is one message.
type Mail struct {
	ID       string
	ThreadID string
	From     string // display name, or the address
	Address  string
	Subject  string
	Snippet  string
	Text     string // plain-text body
	Date     time.Time
	Unread   bool
	Bulk     bool // a mailing list or newsletter (has List-Unsubscribe)
}

// DefaultMailQuery is the mail the paper looks at: the last day, without
// promotions, social updates, spam, trash, or what the reader sent.
const DefaultMailQuery = "newer_than:1d -category:promotions -category:social -in:spam -in:trash -in:sent -in:drafts"

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Filename string `json:"filename"`
	Headers  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	Body struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

// Messages returns up to max messages matching query, newest first.
func (a *App) Messages(ctx context.Context, access, query string, max int) ([]Mail, error) {
	if query == "" {
		query = DefaultMailQuery
	}
	v := url.Values{}
	v.Set("q", query)
	v.Set("maxResults", fmt.Sprint(max))
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := a.getJSON(ctx, access, a.ep().Gmail+"/users/me/messages?"+v.Encode(), &list); err != nil {
		return nil, err
	}
	var out []Mail
	for _, m := range list.Messages {
		var msg struct {
			ID           string    `json:"id"`
			ThreadID     string    `json:"threadId"`
			Snippet      string    `json:"snippet"`
			LabelIDs     []string  `json:"labelIds"`
			InternalDate string    `json:"internalDate"`
			Payload      gmailPart `json:"payload"`
		}
		if err := a.getJSON(ctx, access, a.ep().Gmail+"/users/me/messages/"+url.PathEscape(m.ID)+"?format=full", &msg); err != nil {
			return nil, err
		}
		ml := Mail{ID: msg.ID, ThreadID: msg.ThreadID, Snippet: msg.Snippet}
		for _, l := range msg.LabelIDs {
			if l == "UNREAD" {
				ml.Unread = true
			}
		}
		for _, h := range msg.Payload.Headers {
			switch strings.ToLower(h.Name) {
			case "subject":
				ml.Subject = strings.TrimSpace(decodeHeader(h.Value))
			case "from":
				if addr, err := mail.ParseAddress(decodeHeader(h.Value)); err == nil {
					ml.From, ml.Address = addr.Name, addr.Address
				} else {
					ml.From = decodeHeader(h.Value)
				}
			case "list-unsubscribe", "list-id":
				ml.Bulk = true
			}
		}
		if ml.From == "" {
			ml.From = ml.Address
		}
		var ms int64
		fmt.Sscan(msg.InternalDate, &ms)
		ml.Date = time.UnixMilli(ms)
		plain, html := bodies(msg.Payload)
		ml.Text = plain
		if strings.TrimSpace(ml.Text) == "" {
			ml.Text = html // turned into text by the caller
		}
		if ml.Subject == "" {
			ml.Subject = "(No subject)"
		}
		out = append(out, ml)
	}
	return out, nil
}

// bodies finds the plain-text and HTML bodies of a message (not attachments).
func bodies(p gmailPart) (plain, html string) {
	if p.Filename != "" {
		return "", ""
	}
	switch {
	case strings.HasPrefix(p.MimeType, "text/plain"):
		return decodeBody(p.Body.Data), ""
	case strings.HasPrefix(p.MimeType, "text/html"):
		return "", decodeBody(p.Body.Data)
	}
	for _, c := range p.Parts {
		pl, h := bodies(c)
		if plain == "" {
			plain = pl
		}
		if html == "" {
			html = h
		}
	}
	return plain, html
}

func decodeBody(s string) string {
	b, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return ""
		}
	}
	return string(b)
}

var wordDecoder = new(mime.WordDecoder)

func decodeHeader(s string) string {
	if d, err := wordDecoder.DecodeHeader(s); err == nil {
		return d
	}
	return s
}

// Email is the connected account's address, from whichever API was granted.
func (a *App) Email(ctx context.Context, tok Token) (string, error) {
	if tok.Has(ScopeGmail) {
		var p struct {
			Email string `json:"emailAddress"`
		}
		if err := a.getJSON(ctx, tok.Access, a.ep().Gmail+"/users/me/profile", &p); err != nil {
			return "", err
		}
		return p.Email, nil
	}
	var c struct {
		ID string `json:"id"`
	}
	if err := a.getJSON(ctx, tok.Access, a.ep().Calendar+"/calendars/primary", &c); err != nil {
		return "", err
	}
	return c.ID, nil
}
