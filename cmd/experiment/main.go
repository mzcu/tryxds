// Command experiment replays the retry storm several times with each protection of one
// comparison, in random order, and compares them. It uses the API of a running mesh.
//
// The comparison goes to stderr, and every second of every run to stdout as CSV.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"tryxds/internal/incident"
)

func main() {
	log.SetFlags(log.Ltime)
	url := flag.String("url", "http://localhost:8090", "address of the control plane")
	repeats := flag.Int("repeats", 3, "runs with each protection")
	compare := flag.String("compare", incident.Comparisons[0].Name, "what to compare: retries or deadlines")
	flag.Parse()
	n := slices.IndexFunc(incident.Comparisons, func(c incident.Comparison) bool { return c.Name == *compare })
	if n < 0 {
		log.Fatalf("no comparison %q", *compare)
	}
	if err := run(*url+"/api/incident", incident.Comparisons[n].Protections, *repeats); err != nil {
		log.Fatal(err)
	}
}

func run(url string, protections []incident.Protection, repeats int) error {
	var plan []incident.Protection
	for range repeats {
		round := slices.Clone(protections)
		rand.Shuffle(len(round), func(i, j int) { round[i], round[j] = round[j], round[i] })
		plan = append(plan, round...)
	}
	out := csv.NewWriter(os.Stdout)
	if err := out.Write(strings.Split("run,protection,second,phase,sent,ok,p50_ms,p99_ms,arrived,rejected,expired,done,wasted,queued", ",")); err != nil {
		return err
	}
	results := map[incident.Protection][]incident.Summary{}
	for n, p := range plan {
		log.Printf("run %d of %d: %s", n+1, len(plan), p)
		r, err := replay(url, p)
		if err != nil {
			return err
		}
		results[p] = append(results[p], r.Summary)
		for _, pt := range r.Points {
			err := out.Write([]string{
				strconv.Itoa(r.ID), string(p), strconv.Itoa(pt.Second), pt.Phase, strconv.Itoa(pt.Sent), strconv.Itoa(pt.OK),
				cell(pt.P50Ms), cell(pt.P99Ms), cell(pt.Arrived), cell(pt.Rejected), cell(pt.Expired), cell(pt.Done), cell(pt.Wasted), cell(pt.Queued),
			})
			if err != nil {
				return err
			}
		}
		if out.Flush(); out.Error() != nil {
			return out.Error()
		}
	}
	return report(os.Stderr, protections, results)
}

func replay(url string, p incident.Protection) (incident.Run, error) {
	body, err := json.Marshal(map[string]incident.Protection{"protection": p})
	if err != nil {
		return incident.Run{}, err
	}
	v, err := view(http.Post(url, "application/json", bytes.NewReader(body)))
	if err != nil {
		return incident.Run{}, err
	}
	id := v.Runs[0].ID
	for {
		time.Sleep(time.Second)
		if v, err = view(http.Get(url)); err != nil {
			return incident.Run{}, err
		}
		n := slices.IndexFunc(v.Runs, func(r incident.Run) bool { return r.ID == id })
		if n < 0 {
			return incident.Run{}, fmt.Errorf("run %d is gone, was the mesh restarted?", id)
		}
		switch r := v.Runs[n]; r.State {
		case incident.Complete:
			return r, nil
		case incident.Stopped:
			return r, fmt.Errorf("run %d was stopped %s", id, r.Error)
		}
	}
}

func view(res *http.Response, err error) (incident.View, error) {
	var v incident.View
	if err != nil {
		return v, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(res.Body)
		return v, fmt.Errorf("%s: %s", res.Status, bytes.TrimSpace(msg))
	}
	return v, json.NewDecoder(res.Body).Decode(&v)
}

func cell[T int64 | float64](v *T) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

// report shows the values of all runs, as an average would hide that some recover and
// others don't.
func report(w io.Writer, protections []incident.Protection, results map[incident.Protection][]incident.Summary) error {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "\nprotection\tok before %\tok slow %\tok after %\tcalls per request after\twasted after %\trecovered after s")
	for _, p := range protections {
		each := func(show func(incident.Summary) string) string {
			var out []string
			for _, s := range results[p] {
				out = append(out, show(s))
			}
			return strings.Join(out, " ")
		}
		ok := func(phase string) string {
			return each(func(s incident.Summary) string { return fmt.Sprintf("%.1f", 100*s.OK[phase]) })
		}
		fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p, ok("before"), ok("slow"), ok("after"),
			each(func(s incident.Summary) string { return fmt.Sprintf("%.2f", s.AttemptsPerRequest["after"]) }),
			each(func(s incident.Summary) string { return fmt.Sprintf("%.0f", 100*s.Wasted["after"]) }),
			each(func(s incident.Summary) string {
				if s.RecoverySeconds == nil {
					return "never"
				}
				return strconv.Itoa(*s.RecoverySeconds)
			}))
	}
	return t.Flush()
}
