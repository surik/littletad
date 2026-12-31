// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// Load makes many SIP calls to a node at once, with sound both ways, and
// says whether every call got its sound in time and what that took. run.sh
// starts it next to a node, in the node's PID namespace (for its CPU time).
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const frame = 20 * time.Millisecond

var (
	node   = flag.String("node", "tad-node:5060", "the node")
	user   = flag.String("user", "play", "the number to call")
	count  = flag.Int("calls", 10, "calls at once")
	room   = flag.Int("room", 0, "callers in one room (header X-Room), 0: no rooms")
	talk   = flag.Int("talk", 0, "how many of a room speak, 0: all")
	codec  = flag.String("codec", "PCMA", "PCMA or G722")
	rate   = flag.Int("rate", 25, "new calls a second")
	settle = flag.Duration("settle", 3*time.Second, "before measuring")
	length = flag.Duration("time", 10*time.Second, "measured time")
	spin   = flag.Bool("spin", false, "be the yardstick: keep a core busy and count what it does")
	yard   = flag.String("yardstick", "yardstick:9", "where -spin runs")
)

// What a core does is told in units of this many rounds of the yardstick's
// loop a second: a fast core of an Apple M2 Pro at full speed.
const unit = 0.54e9

var overslept atomic.Int64 // the longest a sender of ours came too late, ns

type call struct {
	id, from, to, target string
	n                    int
	sip                  chan string
	rtp                  *net.UDPConn
	remote               *net.UDPAddr
	talks                bool

	mu     sync.Mutex
	last   time.Time
	seq    uint16
	got    int
	lost   int
	gaps   []time.Duration
	loud   int // packets with sound, not silence
	remHup atomic.Bool
}

var (
	sock      *net.UDPConn
	self      string
	pt        = 8
	calls     sync.Map
	measuring atomic.Bool
	stop      = make(chan struct{})
	status    = regexp.MustCompile(`^SIP/2\.0 (\d+)`)
	toTag     = regexp.MustCompile(`(?mi)^To:.*;tag=([^;\s]+)`)
	contact   = regexp.MustCompile(`(?mi)^Contact:.*<([^>]+)>`)
	callID    = regexp.MustCompile(`(?mi)^Call-ID:\s*(\S+)`)
	cLine     = regexp.MustCompile(`(?m)^c=IN IP4 (\S+)`)
	mLine     = regexp.MustCompile(`(?m)^m=audio (\d+) \S+ (\d+)`)
	echoed    = regexp.MustCompile(`(?mi)^(Via|From|To|Call-ID|CSeq):.*\r\n`)
)

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "load: "+format+"\n", a...)
	os.Exit(1)
}

func send(m string) { _, _ = sock.Write([]byte(m)) }

func (c *call) request(method string, cseq int, body, extra string) string {
	uri, to := c.target, "<sip:"+*user+"@"+*node+">"
	if c.to != "" {
		to += ";tag=" + c.to
	}
	if body != "" {
		extra += "Content-Type: application/sdp\r\n"
	}
	return fmt.Sprintf("%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK%s%s%d\r\n"+
		"Max-Forwards: 70\r\nFrom: <sip:%d@%s>;tag=%s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\n"+
		"Contact: <sip:load@%s>\r\n%sContent-Length: %d\r\n\r\n%s",
		method, uri, self, c.id, method, cseq, 1000+c.n, self, c.from, to, c.id, cseq, method,
		self, extra, len(body), body)
}

func sipLoop() {
	buf := make([]byte, 65536)
	for {
		n, err := sock.Read(buf)
		if err != nil {
			return
		}
		m := string(buf[:n])
		id := callID.FindStringSubmatch(m)
		if id == nil {
			continue
		}
		v, ok := calls.Load(id[1])
		if !ok {
			continue
		}
		c := v.(*call)
		if status.MatchString(m) {
			select {
			case c.sip <- m:
			default:
			}
			continue
		}
		if strings.HasPrefix(m, "ACK") {
			continue
		}
		if strings.HasPrefix(m, "BYE") {
			c.remHup.Store(true)
		}
		r := "SIP/2.0 200 OK\r\n" + strings.Join(echoed.FindAllString(m, -1), "") + "Content-Length: 0\r\n\r\n"
		send(r)
	}
}

// wait sends m until a final answer comes.
func (c *call) wait(m string) (string, error) {
	resend := time.NewTicker(500 * time.Millisecond)
	defer resend.Stop()
	limit := time.After(10 * time.Second)
	send(m)
	early := false
	for {
		select {
		case r := <-c.sip:
			if code := status.FindStringSubmatch(r)[1]; code[0] != '1' {
				return r, nil
			}
			early = true
		case <-resend.C:
			if !early {
				send(m)
			}
		case <-limit:
			return "", fmt.Errorf("no answer")
		}
	}
}

func (c *call) start() error {
	var err error
	if c.rtp, err = net.ListenUDP("udp4", nil); err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(self)
	name := map[int]string{8: "PCMA/8000", 9: "G722/8000"}[pt]
	sdp := fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\n"+
		"m=audio %d RTP/AVP %d\r\na=rtpmap:%d %s\r\na=ptime:20\r\na=sendrecv\r\n",
		host, host, c.rtp.LocalAddr().(*net.UDPAddr).Port, pt, pt, name)
	extra := ""
	if *room > 0 {
		extra = fmt.Sprintf("X-Room: load-%d\r\n", c.n / *room)
	}
	r, err := c.wait(c.request("INVITE", 1, sdp, extra))
	if err != nil {
		return err
	}
	if tag := toTag.FindStringSubmatch(r); tag != nil {
		c.to = tag[1]
	}
	if u := contact.FindStringSubmatch(r); u != nil {
		c.target = u[1]
	}
	send(c.request("ACK", 1, "", ""))
	if code := status.FindStringSubmatch(r)[1]; code != "200" {
		return fmt.Errorf("answer %s", code)
	}
	ip, m := cLine.FindStringSubmatch(r), mLine.FindStringSubmatch(r)
	if ip == nil || m == nil || m[2] != strconv.Itoa(pt) {
		return fmt.Errorf("no sound in the answer, or another codec")
	}
	port, _ := strconv.Atoi(m[1])
	c.remote = &net.UDPAddr{IP: net.ParseIP(ip[1]), Port: port}
	go c.receive()
	go c.speak()
	return nil
}

func (c *call) hangup() {
	_, _ = c.wait(c.request("BYE", 2, "", ""))
	c.rtp.Close()
}

// speak sends a packet every 20 ms: quiet noise, or silence.
func (c *call) speak() {
	p := make([]byte, 12+160)
	p[0], p[1] = 0x80, byte(pt)
	binary.BigEndian.PutUint32(p[8:], rand.Uint32())
	time.Sleep(time.Duration(rand.Int63n(int64(frame)))) // callers are not in step
	next := time.Now()
	for i := uint32(0); ; i++ {
		select {
		case <-stop:
			return
		default:
		}
		binary.BigEndian.PutUint16(p[2:], uint16(i))
		binary.BigEndian.PutUint32(p[4:], i*160)
		for k := range p[12:] {
			switch {
			case !c.talks && pt == 8:
				p[12+k] = 0xD5
			case !c.talks:
				p[12+k] = 0xFF
			case pt == 8:
				p[12+k] = byte(rand.Intn(2)<<7|4<<4|rand.Intn(16)) ^ 0x55
			default:
				p[12+k] = byte(rand.Intn(256))
			}
		}
		_, _ = c.rtp.WriteToUDP(p, c.remote)
		next = next.Add(frame)
		time.Sleep(time.Until(next))
		if late := int64(time.Since(next)); measuring.Load() && late > overslept.Load() {
			overslept.Store(late)
		}
	}
}

func (c *call) receive() {
	buf := make([]byte, 2048)
	for {
		n, err := c.rtp.Read(buf)
		if err != nil {
			return
		}
		now := time.Now()
		if n < 13 || int(buf[1]&0x7F) != pt {
			continue
		}
		seq := binary.BigEndian.Uint16(buf[2:])
		c.mu.Lock()
		if measuring.Load() {
			if !c.last.IsZero() {
				c.gaps = append(c.gaps, now.Sub(c.last))
				if d := seq - c.seq; d > 1 && d < 1000 {
					c.lost += int(d) - 1
				}
			}
			c.got++
			for _, b := range buf[12:n] {
				if b|0x80 != 0xD5 {
					c.loud++
					break
				}
			}
		}
		c.last, c.seq = now, seq
		c.mu.Unlock()
	}
}

// cpu is the processor time of the node, in seconds: all of it and that of
// each thread; and its memory in MB.
func cpu() (total float64, threads map[string]float64, mb float64) {
	threads = map[string]float64{}
	files, _ := filepath.Glob("/proc/1/task/*/stat")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		w := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		u, _ := strconv.ParseFloat(w[11], 64)
		s, _ := strconv.ParseFloat(w[12], 64)
		threads[f] = (u + s) / 100
		total += threads[f]
	}
	b, _ := os.ReadFile("/proc/1/statm")
	if w := strings.Fields(string(b)); len(w) > 1 {
		pages, _ := strconv.ParseFloat(w[1], 64)
		mb = pages * float64(os.Getpagesize()) / 1e6
	}
	return
}

// spinner runs on the node's core and takes only what the node leaves. Asked
// over UDP it says how many rounds it made in how much CPU time: how fast the
// core is right now. Processors change their speed, and a virtual machine
// moves between fast and slow cores; CPU time alone would not compare.
func spinner() {
	runtime.LockOSThread()
	l, err := net.ListenPacket("udp4", ":9")
	if err != nil {
		fail("%v", err)
	}
	buf := make([]byte, 16)
	x, rounds := uint64(88172645463325252), 0
	for {
		for range 1 << 20 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
		}
		rounds += 1 << 20
		_ = l.SetReadDeadline(time.Now().Add(10 * time.Microsecond))
		if _, from, err := l.ReadFrom(buf); err == nil {
			var u syscall.Rusage
			_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
			s := float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6
			_, _ = l.WriteTo(fmt.Appendf(nil, "%d %f %d", rounds, s, x&1), from)
		}
	}
}

func yardstick() (rounds, seconds float64) {
	c, err := net.Dial("udp4", *yard)
	if err != nil {
		fail("%v", err)
	}
	defer c.Close()
	buf := make([]byte, 100)
	for range 20 {
		_, _ = c.Write([]byte("?"))
		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		if n, err := c.Read(buf); err == nil {
			_, _ = fmt.Sscan(string(buf[:n]), &rounds, &seconds)
			return
		}
	}
	fail("the yardstick does not answer: the core of the node is full")
	return
}

func main() {
	flag.Parse()
	if *spin {
		spinner()
	}
	if *codec == "G722" {
		pt = 9
	}
	addr, err := net.ResolveUDPAddr("udp4", *node)
	if err != nil {
		fail("%v", err)
	}
	if sock, err = net.DialUDP("udp4", nil, addr); err != nil {
		fail("%v", err)
	}
	_ = sock.SetReadBuffer(4 << 20)
	self = sock.LocalAddr().String()
	go sipLoop()

	var up []*call
	refused := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range *count {
		c := &call{n: i, id: fmt.Sprintf("load%d-%08x", i, rand.Uint32()), sip: make(chan string, 8),
			from: strconv.Itoa(i), target: "sip:" + *user + "@" + *node,
			talks: *room == 0 || *talk == 0 || i%*room < *talk}
		calls.Store(c.id, c)
		wg.Go(func() {
			err := c.start()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				refused[err.Error()]++
				return
			}
			up = append(up, c)
		})
		time.Sleep(time.Second / time.Duration(*rate))
	}
	wg.Wait()
	time.Sleep(*settle)

	cpu0, threads0, _ := cpu()
	r0, s0 := yardstick()
	t0 := time.Now()
	measuring.Store(true)
	time.Sleep(*length)
	measuring.Store(false)
	took := time.Since(t0).Seconds()
	cpu1, threads1, mb := cpu()
	r1, s1 := yardstick()
	speed := (r1 - r0) / (s1 - s0) / unit

	want := took / frame.Seconds()
	worst, got, lost, loud, dropped := 1.0, 0, 0, 0, 0
	var gaps []time.Duration
	for _, c := range up {
		c.mu.Lock()
		worst = min(worst, float64(c.got)/want)
		got, lost, loud = got+c.got, lost+c.lost, loud+c.loud
		gaps = append(gaps, c.gaps...)
		if c.remHup.Load() {
			dropped++
		}
		c.mu.Unlock()
	}
	busiest := 0.0
	for t, s := range threads1 {
		busiest = math.Max(busiest, (s-threads0[t])/took*100)
	}
	slices.Sort(gaps)
	at := func(q float64) float64 {
		if len(gaps) == 0 {
			return 0
		}
		return gaps[int(q*float64(len(gaps)-1))].Seconds() * 1000
	}
	late := 0
	for _, g := range gaps {
		if g > 60*time.Millisecond {
			late++
		}
	}
	n := float64(max(len(up), 1))
	fmt.Printf("%-5s %-4s calls %3d room %3d | cpu %5.1f%% at speed %.2f = %5.1f%% of an M2 Pro core, busiest thread %5.1f%% mem %4.0f MB | "+
		"sound %6.2f%% worst call %6.2f%% lost %d not silent %3.0f%% | gap p50 %4.1f p99 %5.1f p99.9 %5.1f max %5.1f ms, over 60 ms %.3f%%, we were late %.1f ms at most",
		*user, *codec, len(up), *room, (cpu1-cpu0)/took*100, speed, (cpu1-cpu0)/took*100*speed, busiest, mb,
		float64(got)/n/want*100, worst*100, lost, float64(loud)/float64(max(got, 1))*100,
		at(.5), at(.99), at(.999), at(1), float64(late)/float64(max(len(gaps), 1))*100, float64(overslept.Load())/1e6)
	if dropped > 0 {
		fmt.Printf(" | %d hung up by the node", dropped)
	}
	for why, k := range refused {
		fmt.Printf(" | %d not up: %s", k, why)
	}
	fmt.Println()

	for _, c := range up {
		wg.Go(c.hangup)
		time.Sleep(2 * time.Millisecond)
	}
	wg.Wait()
	close(stop)
}
