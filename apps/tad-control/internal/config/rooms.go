// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"littletad/tad-control/internal/proto"
)

// maxRoom is the most people a room may be set to take.
const maxRoom = 1000

// checkRooms checks the rooms of the file as a node does, and their names.
// Its messages name a room, not its PINs.
func checkRooms(rooms []proto.Room) error {
	for i, r := range rooms {
		name := r.Title()
		switch {
		case !reRoom.MatchString(r.Room):
			return fmt.Errorf("room %q: letters, digits, _ - and . only, 63 at most", r.Room)
		case utf8.RuneCountInString(r.Name) > 40 || strings.ContainsFunc(r.Name, unicode.IsControl):
			return fmt.Errorf("room %s: the name has 40 characters at most, on one line", r.Room)
		case !pinForm.MatchString(r.PIN), r.ListenPIN != "" && !pinForm.MatchString(r.ListenPIN),
			r.HostPIN != "" && !pinForm.MatchString(r.HostPIN):
			return fmt.Errorf("%s: a PIN is 4 to 8 digits", name)
		case r.Max < 0 || r.Max > maxRoom:
			return fmt.Errorf("%s: 1 to %d people", name, maxRoom)
		case clash(r.PIN, r.ListenPIN), clash(r.PIN, r.HostPIN), clash(r.ListenPIN, r.HostPIN):
			return fmt.Errorf("%s: its PINs must differ, and none may begin with another", name)
		case r.Record && strings.HasPrefix(r.Room, "."):
			return fmt.Errorf("%s: cannot be recorded, its id begins with a dot", name)
		case r.HostPIN == "" && (r.WaitForHost || r.EndAfterHost != nil):
			return fmt.Errorf("%s: give the host a PIN", name)
		case r.EndAfterHost != nil && (*r.EndAfterHost < 0 || *r.EndAfterHost > 3600):
			return fmt.Errorf("%s: end_after_host_s is 0 to 3600", name)
		}
		for _, o := range rooms[:i] {
			if o.Room == r.Room {
				return fmt.Errorf("room %s: there are two", r.Room)
			}
			if strings.EqualFold(o.Title(), name) {
				return fmt.Errorf("there is a room %s already", o.Title())
			}
			for _, p := range []string{o.PIN, o.ListenPIN, o.HostPIN} {
				if clash(p, r.PIN) || clash(p, r.ListenPIN) || clash(p, r.HostPIN) {
					return fmt.Errorf("too close to a PIN of %s: none may begin with another", o.Title())
				}
			}
		}
	}
	return nil
}

var reRoom = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)

// clash: one PIN begins with the other. A node takes a PIN as soon as it is
// complete, so the longer one could never be typed.
func clash(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

// easy says whether a PIN is one of those tried first: 4444, 1234, 8765.
func easy(pin string) bool {
	return strings.Trim(pin, pin[:1]) == "" ||
		strings.Contains("01234567890", pin) || strings.Contains("09876543210", pin)
}

// Rooms are the conference rooms, as the file has them.
func (s *Store) Rooms() []proto.Room { return s.File().Rooms }

// Room returns one of them.
func (s *Store) Room(id string) (proto.Room, error) {
	for _, r := range s.Rooms() {
		if r.Room == id {
			return r, nil
		}
	}
	return proto.Room{}, os.ErrNotExist
}

// SetRoom adds a room ("": id) or changes room id. The id is made of the
// first name and stays when the name changes: scenarios have it.
func (s *Store) SetRoom(id string, r proto.Room) (*Change, error) {
	r.Name, r.PIN, r.ListenPIN = strings.TrimSpace(r.Name), strings.TrimSpace(r.PIN), strings.TrimSpace(r.ListenPIN)
	r.HostPIN = strings.TrimSpace(r.HostPIN)
	return s.changeFile(func(f *File) error {
		if r.Name == "" {
			return errors.New("give the room a name")
		}
		at := slices.IndexFunc(f.Rooms, func(o proto.Room) bool { return o.Room == id })
		var was proto.Room
		switch {
		case id == "":
			r.Room = s.freeRoom(f.Rooms, fileStem(r.Name))
			f.Rooms = append(f.Rooms, r)
		case at < 0:
			return os.ErrNotExist
		default:
			was = f.Rooms[at]
			r.Room = id
			f.Rooms[at] = r
		}
		// what the file has already is no reason to refuse another name
		for _, p := range []string{r.PIN, r.ListenPIN, r.HostPIN} {
			if pinForm.MatchString(p) && p != was.PIN && p != was.ListenPIN && p != was.HostPIN && easy(p) {
				return errors.New("this PIN is too easy to guess")
			}
		}
		return checkRooms(f.Rooms)
	})
}

// DeleteRoom takes a room out, unless a scenario puts callers into it by name:
// they would go on meeting there, without a limit or a name.
func (s *Store) DeleteRoom(id string) (*Change, error) {
	for _, sc := range s.ScenarioFiles() {
		if slices.Contains(namedRooms(sc.Doc), id) {
			return nil, fmt.Errorf("the scenario %s puts callers into it: change that step first", sc.Name)
		}
	}
	return s.changeFile(func(f *File) error {
		at := slices.IndexFunc(f.Rooms, func(o proto.Room) bool { return o.Room == id })
		if at < 0 {
			return os.ErrNotExist
		}
		f.Rooms = slices.Delete(f.Rooms, at, at+1)
		return nil
	})
}

// freeRoom is stem, or stem-2 and so on: no room there is, and none a
// scenario has made up for itself.
func (s *Store) freeRoom(rooms []proto.Room, stem string) string {
	var taken []string
	for _, r := range rooms {
		taken = append(taken, r.Room)
	}
	for _, sc := range s.ScenarioFiles() {
		taken = append(taken, namedRooms(sc.Doc)...)
	}
	for i, id := 1, stem; ; id = fmt.Sprintf("%s-%d", stem, i) {
		if !slices.Contains(taken, id) {
			return id
		}
		i++
	}
}

// step is what the way of a call through a scenario needs of a block.
type step struct {
	Type    string   `json:"type"`
	Room    string   `json:"room"`
	Rooms   []string `json:"rooms"` // by PIN: only these
	ByPIN   bool     `json:"by_pin"`
	Next    string   `json:"next"`
	Open    string   `json:"open"`
	Options []struct {
		Keys string `json:"keys"`
		Next string `json:"next"`
	} `json:"options"`
}

func steps(doc json.RawMessage) (start string, blocks map[string]step) {
	var sc struct {
		Start  string                     `json:"start"`
		Blocks map[string]json.RawMessage `json:"blocks"`
	}
	json.Unmarshal(doc, &sc)
	blocks = map[string]step{}
	for id, raw := range sc.Blocks {
		var b step
		json.Unmarshal(raw, &b)
		blocks[id] = b
	}
	return sc.Start, blocks
}

func namedRooms(doc json.RawMessage) []string {
	var out []string
	_, blocks := steps(doc)
	for _, b := range blocks {
		if b.Type == "room" && b.ByPIN {
			out = append(out, b.Rooms...)
		} else if b.Type == "room" {
			out = append(out, b.Room)
		}
	}
	return out
}

// Way is how a caller gets into a room: the number, the keys of the menus on
// the way, and whether the PIN is asked for then.
type Way struct {
	Node   string
	Number string
	Keys   []string
	PIN    bool
}

var (
	reDial = regexp.MustCompile(`^[0-9*#+]+$`)
	reKeys = regexp.MustCompile(`^[0-9*#]+$`) // no mask
)

// wayTo finds the shortest way of a caller through a scenario to a step that
// asks for a PIN, or that puts them into room.
func wayTo(doc json.RawMessage, room string) (keys []string, pin, ok bool) {
	start, blocks := steps(doc)
	type at struct {
		id   string
		keys []string
	}
	seen := map[string]bool{}
	for queue := []at{{start, nil}}; len(queue) > 0; queue = queue[1:] {
		here := queue[0]
		b, there := blocks[here.id]
		if !there || seen[here.id] {
			continue
		}
		seen[here.id] = true
		if b.Type == "room" {
			if b.ByPIN && (len(b.Rooms) == 0 || slices.Contains(b.Rooms, room)) || room != "" && b.Room == room {
				return here.keys, b.ByPIN, true
			}
			continue
		}
		// what a caller gets who does as told; not the ways of the wrong
		// key, of a closed line or of nobody answering
		if b.Type == "hours" {
			queue = append(queue, at{b.Open, here.keys})
		}
		if b.Type != "menu" && b.Type != "input" && b.Type != "record" {
			queue = append(queue, at{b.Next, here.keys})
		}
		for _, o := range b.Options {
			if reKeys.MatchString(o.Keys) {
				queue = append(queue, at{o.Next, append(slices.Clone(here.keys), o.Keys)})
			}
		}
	}
	return nil, false, false
}

// Ways lists the numbers that lead callers to a room by its PIN, or, with the
// id of a room, right into that one, too.
func (f *File) Ways(room string) []Way {
	var out []Way
	for _, node := range f.NodeIDs() {
		for _, a := range f.Nodes[node].Accounts {
			lines := a.Lines
			if len(lines) == 0 {
				lines = []proto.Line{{Numbers: []string{a.User}, Scenario: a.Scenario}}
			}
			for _, l := range lines {
				keys, pin, ok := wayTo(l.Scenario, room)
				if !ok {
					continue
				}
				var numbers, others []string
				for _, n := range l.Numbers {
					switch c := canon(a.CountryCode, n); {
					case reE164.MatchString(c):
						numbers = append(numbers, c)
					case reDial.MatchString(c):
						others = append(others, c)
					}
				}
				if a.PublicNumber != "" {
					numbers = []string{canon(a.CountryCode, a.PublicNumber)}
				} else if len(numbers) == 0 { // an internal one: better than none
					numbers = others
				}
				for _, n := range numbers {
					if !slices.ContainsFunc(out, func(w Way) bool { return w.Node == node && w.Number == n }) {
						out = append(out, Way{node, n, keys, pin})
					}
				}
			}
		}
	}
	return out
}

// Text is an invitation to a room by this way: the number, what to press, and
// a line that a phone dials all of with one tap (a comma is a pause of two
// seconds).
func (w Way) Text(r proto.Room) string {
	var b strings.Builder
	tap := w.Number
	wait := ""
	if r.WaitForHost { // the PIN of the host is not for everybody
		wait = "\nYou hear music until the host is there.\n"
	}
	if r.Record {
		wait += "\nThe call is recorded.\n"
	}
	fmt.Fprintf(&b, "%s\n%s", r.Title(), Spaced(w.Number))
	for _, k := range w.Keys {
		fmt.Fprintf(&b, ", then press %s", k)
		tap += ",," + k
	}
	if !w.PIN {
		if len(w.Keys) > 0 {
			fmt.Fprintf(&b, "\n\nOne tap: %s", tap)
		}
		return b.String() + "\n" + wait
	}
	fmt.Fprintf(&b, ", PIN %s\n\nOne tap: %s,,%s\n", r.PIN, tap, r.PIN)
	if r.ListenPIN != "" {
		fmt.Fprintf(&b, "\nOnly to listen: PIN %s\nOne tap: %s,,%s\n", r.ListenPIN, tap, r.ListenPIN)
	}
	return b.String() + wait
}

// Spaced sets the country code apart: +49 3012345678. Where the area code
// ends is not known here.
func Spaced(n string) string {
	if !reE164.MatchString(n) {
		return n
	}
	cc := countryCode(n)
	return "+" + cc + " " + n[1+len(cc):]
}
