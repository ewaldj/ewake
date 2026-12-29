package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

type Status struct {
	Key   string `json:"key"`
	State string `json:"state"` // waking | stopping | online | offline | sent | none | error
	Text  string `json:"text"`
}

type State struct {
	Groups      []Group           `json:"groups"`
	Hosts       []Host            `json:"hosts"`
	Credentials []Credential      `json:"credentials"`
	Settings    Settings          `json:"settings"`
	Status      map[string]Status `json:"status"`
	DataPath    string            `json:"dataPath"`
	Warning     string            `json:"warning"`
}

type Service struct {
	mu      sync.Mutex
	path    string
	warning string
	d       data
	status  map[string]Status
	busy    map[string]*task // running wake or shutdown
	secrets Secrets
	winrm   func(ctx context.Context, host string, port int, user, pass, cmd string) error
	ping    func(context.Context, netip.Addr, time.Duration) (time.Duration, error)
	emit    func(Status)
	slots   chan struct{} // limits concurrent pings
	retry   time.Duration
}

func NewService(path string) (*Service, error) {
	d, warn, err := load(path)
	if err != nil {
		return nil, err
	}
	return &Service{path: path, warning: warn, d: d, status: map[string]Status{},
		busy: map[string]*task{}, secrets: &osSecrets{}, ping: ping, winrm: runWinRM,
		emit: func(Status) {}, slots: make(chan struct{}, 128), retry: 2 * time.Second}, nil
}

// Run (not a UI call) connects the status events and checks periodically.
func Run(ctx context.Context, s *Service, emit func(Status)) {
	s.mu.Lock()
	s.emit = emit
	s.mu.Unlock()
	go func() {
		last := time.Time{}
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			s.mu.Lock()
			iv := time.Duration(s.d.Settings.CheckInterval) * time.Second
			s.mu.Unlock()
			if iv > 0 && time.Since(last) >= iv {
				s.checkAndWait(nil)
				last = time.Now()
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) GetState() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Groups: slices.Clone(s.d.Groups), Hosts: slices.Clone(s.d.Hosts), Credentials: slices.Clone(s.d.Credentials), Settings: s.d.Settings,
		Status: map[string]Status{}, DataPath: s.path, Warning: s.warning}
	for k, v := range s.status {
		st.Status[k] = v
	}
	return st
}

// change runs fn on a copy and applies it only if saving
// succeeded.
func (s *Service) change(fn func(d *data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := data{Version: dataVersion, Credentials: slices.Clone(s.d.Credentials), Groups: slices.Clone(s.d.Groups), Hosts: slices.Clone(s.d.Hosts), Settings: s.d.Settings}
	if err := fn(&d); err != nil {
		return err
	}
	if err := save(s.path, d); err != nil {
		return fmt.Errorf("Saving failed: %w", err)
	}
	s.d = d
	return nil
}

func groupExists(d *data, id string) bool {
	return id == "" || slices.ContainsFunc(d.Groups, func(g Group) bool { return g.ID == id })
}

func cleanHost(h *Host) error {
	for _, p := range []*string{&h.Name, &h.Address, &h.Description, &h.Location} {
		*p = strings.TrimSpace(*p)
	}
	e, ok := ParseLine(h.MAC)
	if !ok || e.MAC == "" {
		return errors.New("Not a valid MAC address")
	}
	if e.Error != "" {
		return errors.New(e.Error)
	}
	h.MAC = e.MAC
	// A whole line in the MAC field fills the empty fields.
	if h.Address == "" {
		h.Address = e.Address
	}
	if h.Name == "" {
		h.Name = e.Name
	}
	if h.Description == "" {
		h.Description = e.Description
	}
	if h.Address != "" {
		if ip, ok := parseIP(h.Address); ok {
			h.Address = ip
		} else if !validHostname(h.Address) {
			return fmt.Errorf("%q is neither an IP address nor a host name", h.Address)
		}
	}
	if h.Name == "" {
		h.Name = h.Address
	}
	if h.Name == "" {
		h.Name = h.MAC
	}
	var err error
	h.Broadcasts, err = cleanBroadcasts(h.Broadcasts)
	return err
}

func (s *Service) SaveHost(h Host) (Host, error) {
	if err := cleanHost(&h); err != nil {
		return h, err
	}
	err := s.change(func(d *data) error {
		if !groupExists(d, h.GroupID) {
			return errors.New("Group not found")
		}
		if err := cleanRemote(d, &h); err != nil {
			return err
		}
		h.HostKey = "" // only ShutdownHosts sets it
		for _, o := range d.Hosts {
			if o.MAC == h.MAC && o.ID != h.ID {
				return fmt.Errorf("This MAC address already belongs to “%s”", o.Name)
			}
		}
		if h.ID == "" {
			h.ID = newID()
			d.Hosts = append(d.Hosts, h)
			return nil
		}
		i := slices.IndexFunc(d.Hosts, func(o Host) bool { return o.ID == h.ID })
		if i < 0 {
			return errors.New("Host not found")
		}
		if o := d.Hosts[i]; checkTarget(o.Address, o.Name) == checkTarget(h.Address, h.Name) && o.SSHPort == h.SSHPort && o.Method == h.Method {
			h.HostKey = o.HostKey
		}
		d.Hosts[i] = h
		return nil
	})
	if err == nil {
		go s.checkAndWait([]string{h.ID})
	}
	return h, err
}

func (s *Service) SaveGroup(g Group) (Group, error) {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		return g, errors.New("Please enter a group name")
	}
	err := s.change(func(d *data) error {
		if !groupExists(d, g.ParentID) {
			return errors.New("Parent group not found")
		}
		if g.ID == "" {
			g.ID = newID()
			d.Groups = append(d.Groups, g)
			return nil
		}
		if subtree(d, g.ID)[g.ParentID] {
			return errors.New("A group cannot be moved into itself")
		}
		i := slices.IndexFunc(d.Groups, func(o Group) bool { return o.ID == g.ID })
		if i < 0 {
			return errors.New("Group not found")
		}
		d.Groups[i] = g
		return nil
	})
	return g, err
}

func subtree(d *data, id string) map[string]bool {
	in := map[string]bool{id: true}
	for grew := true; grew; {
		grew = false
		for _, g := range d.Groups {
			if in[g.ParentID] && !in[g.ID] {
				in[g.ID], grew = true, true
			}
		}
	}
	return in
}

// DeleteGroup deletes the group including subgroups and hosts.
func (s *Service) DeleteGroup(id string) error {
	if id == "" {
		return errors.New("Group not found")
	}
	var gone []string
	err := s.change(func(d *data) error {
		in := subtree(d, id)
		d.Groups = slices.DeleteFunc(d.Groups, func(g Group) bool { return in[g.ID] })
		d.Hosts = slices.DeleteFunc(d.Hosts, func(h Host) bool {
			if in[h.GroupID] {
				gone = append(gone, h.ID)
			}
			return in[h.GroupID]
		})
		return nil
	})
	if err == nil {
		s.forget(gone)
	}
	return err
}

func (s *Service) DeleteHosts(ids []string) error {
	err := s.change(func(d *data) error {
		d.Hosts = slices.DeleteFunc(d.Hosts, func(h Host) bool { return slices.Contains(ids, h.ID) })
		return nil
	})
	if err == nil {
		s.forget(ids)
	}
	return err
}

func (s *Service) forget(keys []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		if t := s.busy[k]; t != nil {
			t.cancel()
		}
		delete(s.busy, k)
		delete(s.status, k)
	}
}

func (s *Service) MoveHosts(ids []string, groupID string) error {
	return s.change(func(d *data) error {
		if !groupExists(d, groupID) {
			return errors.New("Group not found")
		}
		for i := range d.Hosts {
			if slices.Contains(ids, d.Hosts[i].ID) {
				d.Hosts[i].GroupID = groupID
			}
		}
		return nil
	})
}

func cleanSettings(n *Settings) error {
	b, err := cleanBroadcasts(n.Broadcasts)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		b = []string{limitedBroadcast.String()}
	}
	n.Broadcasts = b
	if n.WakeTimeout < 10 || n.WakeTimeout > 3600 {
		return errors.New("Please choose a waiting time between 10 and 3600 seconds")
	}
	if n.CheckInterval != 0 && (n.CheckInterval < 5 || n.CheckInterval > 86400) {
		return errors.New("Please choose a check interval of 0 (off) or 5 to 86400 seconds")
	}
	switch n.Language {
	case "":
		n.Language = "en"
	case "en", "de":
	default:
		return errors.New("Unknown language")
	}
	return nil
}

func (s *Service) SaveSettings(n Settings) error {
	if err := cleanSettings(&n); err != nil {
		return err
	}
	return s.change(func(d *data) error { d.Settings = n; return nil })
}

// LocalBroadcasts returns the broadcasts of the networks of this computer.
func (s *Service) LocalBroadcasts() []string {
	out := []string{}
	for _, n := range localNets() {
		if n.pfx.Addr().IsLinkLocalUnicast() {
			continue
		}
		out = append(out, broadcastOf(n.pfx).String()+"  # "+n.name)
	}
	return out
}

func (s *Service) ParseList(text string) []Entry {
	es := ParseText(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	names := map[string]string{}
	for _, h := range s.d.Hosts {
		names[h.MAC] = h.Name
	}
	for i := range es {
		es[i].Existing = names[es[i].MAC]
	}
	return es
}

type ImportResult struct {
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
	Invalid int `json:"invalid"`
}

// ImportList creates hosts. newGroup (optional) is created below groupID.
func (s *Service) ImportList(text, groupID, newGroup string, update bool) (ImportResult, error) {
	var r ImportResult
	var ids []string
	err := s.change(func(d *data) error {
		if !groupExists(d, groupID) {
			return errors.New("Group not found")
		}
		if newGroup = strings.TrimSpace(newGroup); newGroup != "" {
			g := Group{ID: newID(), ParentID: groupID, Name: newGroup}
			i := slices.IndexFunc(d.Groups, func(o Group) bool { return o.ParentID == groupID && o.Name == newGroup })
			if i >= 0 {
				g = d.Groups[i]
			} else {
				d.Groups = append(d.Groups, g)
			}
			groupID = g.ID
		}
		byMAC := map[string]int{}
		for i, h := range d.Hosts {
			byMAC[h.MAC] = i
		}
		for _, e := range ParseText(text) {
			if e.Error != "" {
				r.Invalid++
				continue
			}
			if i, ok := byMAC[e.MAC]; ok {
				if !update {
					r.Skipped++
					continue
				}
				h := &d.Hosts[i]
				if e.Name != "" {
					h.Name = e.Name
				}
				if e.Address != "" {
					if h.Address != e.Address {
						h.HostKey = ""
					}
					h.Address = e.Address
				}
				if e.Description != "" {
					h.Description = e.Description
				}
				ids = append(ids, h.ID)
				r.Updated++
				continue
			}
			h := Host{ID: newID(), GroupID: groupID, MAC: e.MAC, Address: e.Address, Name: e.Name, Description: e.Description}
			if err := errors.Join(cleanHost(&h), cleanRemote(d, &h)); err != nil {
				r.Invalid++
				continue
			}
			byMAC[h.MAC] = len(d.Hosts)
			d.Hosts = append(d.Hosts, h)
			ids = append(ids, h.ID)
			r.Added++
		}
		if r.Added+r.Updated+r.Skipped == 0 {
			return errors.New("The list does not contain a valid MAC address")
		}
		return nil
	})
	if err == nil && len(ids) > 0 {
		go s.checkAndWait(ids)
	}
	return r, err
}

func (s *Service) hostJob(h Host) wakeJob {
	b := h.Broadcasts
	if len(b) == 0 {
		b = s.d.Settings.Broadcasts
	}
	return wakeJob{key: h.ID, mac: h.MAC, target: checkTarget(h.Address, h.Name), broadcasts: b, ports: h.Ports}
}

// checkTarget: stored IP/FQDN, otherwise the name if it is valid for DNS.
func checkTarget(addr, name string) string {
	if addr != "" {
		return addr
	}
	if validHostname(name) {
		return name
	}
	return ""
}

func (s *Service) WakeHosts(ids []string) int {
	s.mu.Lock()
	var jobs []wakeJob
	for _, h := range s.d.Hosts {
		if slices.Contains(ids, h.ID) {
			jobs = append(jobs, s.hostJob(h))
		}
	}
	s.mu.Unlock()
	s.wake(jobs)
	return len(jobs)
}

// WakeList wakes a list without storing it. Status key: "list:<MAC>".
func (s *Service) WakeList(text string) int {
	s.mu.Lock()
	b := s.d.Settings.Broadcasts
	known := map[string]Host{}
	for _, h := range s.d.Hosts {
		known[h.MAC] = h
	}
	var jobs []wakeJob
	seen := map[string]bool{}
	for _, e := range ParseText(text) {
		if e.Error != "" || seen[e.MAC] {
			continue
		}
		seen[e.MAC] = true
		j := wakeJob{key: "list:" + e.MAC, mac: e.MAC, target: checkTarget(e.Address, e.Name), broadcasts: b, ports: defaultPorts}
		if h, ok := known[e.MAC]; ok {
			hj := s.hostJob(h)
			j.broadcasts, j.ports = hj.broadcasts, hj.ports
			if j.target == "" {
				j.target = hj.target
			}
		}
		jobs = append(jobs, j)
	}
	s.mu.Unlock()
	s.wake(jobs)
	return len(jobs)
}

func (s *Service) set(st Status) {
	s.mu.Lock()
	s.status[st.Key] = st
	emit := s.emit
	s.mu.Unlock()
	emit(st)
}

type task struct{ cancel context.CancelFunc }

// begin starts a task for key and cancels a running one. The final status
// from finish only counts if the task is still the current one.
func (s *Service) begin(key string) (context.Context, func(Status)) {
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{cancel}
	s.mu.Lock()
	if old := s.busy[key]; old != nil {
		old.cancel()
	}
	s.busy[key] = t
	s.mu.Unlock()
	return ctx, func(st Status) {
		cancel()
		s.mu.Lock()
		current := s.busy[key] == t
		if current {
			delete(s.busy, key)
		}
		s.mu.Unlock()
		if current {
			s.set(st)
		}
	}
}

func (s *Service) timeout() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Duration(s.d.Settings.WakeTimeout) * time.Second
}

// wake first checks whether a host is already running and wakes only the others.
func (s *Service) wake(jobs []wakeJob) {
	timeout := s.timeout()
	ctxs := make([]context.Context, len(jobs))
	finish := make([]func(Status), len(jobs))
	for i, j := range jobs {
		ctxs[i], finish[i] = s.begin(j.key)
		s.set(Status{j.key, "waking", "Checking …"})
	}
	go func() {
		online := make([]bool, len(jobs))
		var wg sync.WaitGroup
		for i, j := range jobs {
			if j.target == "" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if st := s.probe(ctxs[i], j.key, j.target, j.ports); st.State == "online" {
					online[i] = true
					st.Text = fmt.Sprintf("Was already running · %s", strings.TrimPrefix(st.Text, "Online · "))
					finish[i](st)
				}
			}()
		}
		wg.Wait()
		var send []wakeJob
		for i, j := range jobs {
			if !online[i] && ctxs[i].Err() == nil {
				send = append(send, j)
				s.set(Status{j.key, "waking", "Waking …"})
			}
		}
		errs := sendAll(send)
		for i, j := range jobs {
			if !online[i] {
				go func() { finish[i](s.waitOnline(ctxs[i], j, timeout, errs[j.key])) }()
			}
		}
	}()
}

func (s *Service) waitOnline(ctx context.Context, j wakeJob, timeout time.Duration, sendErr error) Status {
	if sendErr != nil && countErrs(sendErr) >= len(j.broadcasts) {
		return Status{j.key, "error", fmt.Sprintf("Sending failed: %s", explain(sendErr))}
	}
	note := ""
	if sendErr != nil {
		note = fmt.Sprintf(" (not sent to %s)", explain(sendErr))
	}
	if j.target == "" {
		return Status{j.key, "sent", "Sent, no IP/DNS for the check" + note}
	}
	end := time.Now().Add(timeout)
	for {
		st := s.probe(ctx, j.key, j.target, j.ports)
		if st.State == "online" {
			st.Text += note
			return st
		}
		if ctx.Err() != nil {
			return st
		}
		if time.Now().After(end) {
			if st.State == "offline" {
				st.Text = fmt.Sprintf("No answer after %d s", int(timeout.Seconds()))
			}
			st.Text += note
			return st
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.retry):
		}
	}
}

func countErrs(err error) int {
	if m, ok := err.(interface{ Unwrap() []error }); ok {
		return len(m.Unwrap())
	}
	return 1
}

func explain(err error) string {
	t := strings.ReplaceAll(err.Error(), "\n", "; ")
	if strings.Contains(t, "no route to host") {
		t += " – on macOS, please allow “Local Network” for this app (System Settings › Privacy & Security)"
	}
	return t
}

// CheckHosts checks in the background; empty ids = all.
func (s *Service) CheckHosts(ids []string) { go s.checkAndWait(ids) }

func (s *Service) checkAndWait(ids []string) {
	s.mu.Lock()
	var jobs []wakeJob
	for _, h := range s.d.Hosts {
		if (len(ids) == 0 || slices.Contains(ids, h.ID)) && s.busy[h.ID] == nil {
			jobs = append(jobs, s.hostJob(h))
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := Status{j.key, "none", "No IP/DNS stored"}
			if j.target != "" {
				st = s.probe(context.Background(), j.key, j.target, j.ports)
				s.mu.Lock()
				was := s.status[j.key].State
				s.mu.Unlock()
				if was == "online" && st.State != "online" { // one lost packet is not an outage
					st = s.probe(context.Background(), j.key, j.target, j.ports)
				}
			}
			// A wake or delete started in the meantime takes precedence.
			s.mu.Lock()
			skip := s.busy[j.key] != nil || !slices.ContainsFunc(s.d.Hosts, func(h Host) bool { return h.ID == j.key })
			s.mu.Unlock()
			if !skip {
				s.set(st)
			}
		}()
	}
	wg.Wait()
}
