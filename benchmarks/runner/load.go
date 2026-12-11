package main

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type phase struct {
	Name    string
	Payload []byte
	Rate    float64 // requests/s per endpoint per container
}

var phases = []phase{
	{"small.json (~190 B)", small, 400},
	{"medium.json (~11 KB)", medium, 150},
	{"large.json (~770 KB)", large, 8},
	{"nonjson (form, ~235 B)", payloads[3].Body, 400},
	{"empty body", []byte{}, 400},
}

// webhook traffic mix, same for every phase
var webhookMix = []req{
	{Path: "/webhook", CType: ctJSON, Body: waMessage("15550000001", "text", "15559990001")},
	{Path: "/webhook", CType: ctJSON, Body: waMessage("15550000002", "image", "15559990002")},
	{Path: "/webhook", CType: ctJSON, Body: waReceipt("15550000001", "delivered")},
	{Path: "/webhook", CType: ctJSON, Body: waMessage("15550000001", "text", "15559990003")},
	{Path: "/webhook", CType: "application/x-www-form-urlencoded", Body: []byte("not=json")},
	{Path: "/webhook", CType: ctJSON, Body: waMessage("15550000009", "text", "15559990001")},
}

const maxInflight = 512 // per endpoint; above this a request is counted as dropped

type stats struct {
	mu       sync.Mutex
	lat      []time.Duration
	status   map[int]int
	intactOK int
	intactN  int
	dropped  int
	errs     int
}

type contStats struct {
	CPUCores, USecPerReq float64
	Reqs                 int
	MemAvg, MemMax       int64
}

type phaseResult struct {
	Elapsed time.Duration
	Cont    map[string]contStats
	EP      map[string]*stats // "<container> <route>"
}

func runPhase(ph phase) phaseResult {
	rate := ph.Rate * rateScale
	// warmup, not measured
	drive(ph, rate, warmupDur, nil)

	cpu0 := map[string]int64{}
	for _, c := range containers {
		cpu0[c] = cpuUsec(c)
	}
	stop := make(chan struct{})
	memDone := make(chan map[string][2]int64)
	go sampleMem(stop, memDone)

	eps := map[string]*stats{}
	for _, c := range containers {
		for _, r := range routes {
			eps[c+" "+r.Name] = &stats{status: map[int]int{}}
		}
	}
	t0 := time.Now()
	drive(ph, rate, phaseDur, eps)
	elapsed := time.Since(t0)
	close(stop)
	mem := <-memDone

	res := phaseResult{Elapsed: elapsed, Cont: map[string]contStats{}, EP: eps}
	for _, c := range containers {
		used := cpuUsec(c) - cpu0[c]
		n := 0
		for _, r := range routes {
			n += len(eps[c+" "+r.Name].lat)
		}
		cs := contStats{CPUCores: float64(used) / float64(elapsed.Microseconds()), Reqs: n, MemAvg: mem[c][0], MemMax: mem[c][1]}
		if n > 0 {
			cs.USecPerReq = float64(used) / float64(n)
		}
		res.Cont[c] = cs
	}
	for _, s := range eps {
		slices.Sort(s.lat)
	}
	return res
}

// drive sends open-loop traffic to every endpoint of every container at once.
func drive(ph phase, rate float64, dur time.Duration, eps map[string]*stats) {
	var wg sync.WaitGroup
	for _, c := range containers {
		for _, r := range routes {
			var st *stats
			if eps != nil {
				st = eps[c+" "+r.Name]
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				pace(r, r.port(c), ph, rate, dur, st)
			}()
		}
	}
	wg.Wait()
}

func pace(r route, port int, ph phase, rate float64, dur time.Duration, st *stats) {
	interval := time.Duration(float64(time.Second) / rate)
	sem := make(chan struct{}, maxInflight)
	var wg sync.WaitGroup
	var mix atomic.Int64
	start := time.Now()
	end := start.Add(dur)
	for i := 0; ; i++ {
		next := start.Add(time.Duration(i) * interval)
		if !next.Before(end) {
			break
		}
		time.Sleep(time.Until(next))
		q := req{CType: ctJSON, Body: ph.Payload}
		if r.Kind == "webhook" {
			q = webhookMix[int(mix.Add(1))%len(webhookMix)]
		}
		select {
		case sem <- struct{}{}:
		default:
			if st != nil {
				st.mu.Lock()
				st.dropped++
				st.mu.Unlock()
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			t := time.Now()
			res, err := do(port, q)
			d := time.Since(t)
			if st == nil {
				return
			}
			st.mu.Lock()
			defer st.mu.Unlock()
			if err != nil {
				st.errs++
				return
			}
			st.lat = append(st.lat, d)
			st.status[res.Status]++
			if r.Kind == "proxy" && res.Status == 200 {
				st.intactN++
				if res.BodyLen == len(q.Body) {
					st.intactOK++
				}
			}
		}()
	}
	wg.Wait()
}

// sampleMem samples memory.current of each container every 50ms; returns avg and max.
func sampleMem(stop <-chan struct{}, done chan<- map[string][2]int64) {
	sum := map[string]int64{}
	max := map[string]int64{}
	n := 0
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	sample := func() {
		for _, c := range containers {
			v := readInt(c, "memory.current")
			sum[c] += v
			if v > max[c] {
				max[c] = v
			}
		}
		n++
	}
	sample()
	for {
		select {
		case <-tick.C:
			sample()
		case <-stop:
			sample()
			out := map[string][2]int64{}
			for _, c := range containers {
				out[c] = [2]int64{sum[c] / int64(n), max[c]}
			}
			done <- out
			return
		}
	}
}

func pct(lat []time.Duration, p float64) time.Duration {
	if len(lat) == 0 {
		return 0
	}
	i := int(float64(len(lat)-1) * p)
	return lat[i]
}
