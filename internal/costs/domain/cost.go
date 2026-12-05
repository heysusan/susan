package domain

import (
	"cmp"
	"math/big"
	"slices"
	"time"
)

// ModelUsage is the tokens of one model in a run. BreakdownKnown is false when the source gives only Total.
type ModelUsage struct {
	Model                       string
	Total, Input, Output, Cache int64
	BreakdownKnown              bool
}

// Reservation is the CPU and memory a run reserved.
type Reservation struct{ CPUMilli, MemoryBytes int64 }

// Rates are the cluster rates of the installation.
type Rates struct{ CoreHour, GiBHour Micros }

// RunFacts is what the costs need to know of a run.
type RunFacts struct {
	ID, Project           string
	StartedAt, FinishedAt time.Time
	Active                bool
	Usage                 []ModelUsage
	Reserved              *Reservation
}

// ModelLine is the cost of one model. Label is the model id when the model is unpriced.
type ModelLine struct {
	Model, Label      string
	Tokens            int64
	Amount            Micros
	Priced, Estimated bool
}

// ClusterStatus tells whether a cluster amount could be computed.
type ClusterStatus string

const (
	ClusterPriced        ClusterStatus = "priced"
	ClusterNoReservation ClusterStatus = "no-reservation"
	ClusterNoRate        ClusterStatus = "no-rate"
)

// ClusterCost is the cost of the reserved resources of a run.
type ClusterCost struct {
	Status                         ClusterStatus
	Amount                         Micros
	CPUMilli, MemoryBytes, Seconds int64
	Ongoing                        bool
}

// Cost is the cost of a run, an item or a month.
type Cost struct {
	Models                 []ModelLine
	ModelAmount            Micros
	Cluster                ClusterCost
	Total                  Micros
	Tokens, UnpricedTokens int64
	Estimated              bool
	Runs                   int
}

// RunCost prices a run. A nil rates means the rates are not configured.
func RunCost(r RunFacts, t PriceTable, rates *Rates, now time.Time) Cost {
	c := Cost{Runs: 1, Cluster: clusterCost(r, rates, now)}
	for _, u := range r.Usage {
		l := ModelLine{Model: u.Model, Label: u.Model, Tokens: u.Total}
		c.Tokens += u.Total
		p, ok := t.Lookup(u.Model, r.StartedAt.UTC())
		if !ok {
			c.UnpricedTokens += u.Total
			c.Models = append(c.Models, l)
			continue
		}
		l.Label, l.Priced = p.Label, true
		var n int64
		if u.BreakdownKnown {
			n = u.Input*int64(p.Input) + u.Output*int64(p.Output) + u.Cache*int64(p.Cache)
		} else {
			n = u.Total * int64(max(p.Input, p.Output))
			l.Estimated, c.Estimated = true, true
		}
		l.Amount = roundDiv(big.NewInt(n), big.NewInt(1_000_000))
		c.ModelAmount += l.Amount
		c.Models = append(c.Models, l)
	}
	c.Total = c.ModelAmount + c.Cluster.Amount
	return c
}

func clusterCost(r RunFacts, rates *Rates, now time.Time) ClusterCost {
	if r.Reserved == nil {
		return ClusterCost{Status: ClusterNoReservation}
	}
	end := r.FinishedAt
	if r.Active {
		end = now
	}
	c := ClusterCost{
		Status:      ClusterNoRate,
		CPUMilli:    r.Reserved.CPUMilli,
		MemoryBytes: r.Reserved.MemoryBytes,
		Seconds:     int64(end.Sub(r.StartedAt) / time.Second),
		Ongoing:     r.Active,
	}
	if rates == nil {
		return c
	}
	// cpuMilli*s*coreHour/3 600 000 + bytes*s*gibHour/(GiB*3 600), on the common denominator 3 600 000*GiB.
	const gibBytes = 1 << 30
	s := big.NewInt(c.Seconds)
	cpu := new(big.Int).Mul(big.NewInt(c.CPUMilli), big.NewInt(int64(rates.CoreHour)))
	cpu.Mul(cpu, big.NewInt(gibBytes))
	mem := new(big.Int).Mul(big.NewInt(c.MemoryBytes), big.NewInt(int64(rates.GiBHour)))
	mem.Mul(mem, big.NewInt(1_000))
	n := cpu.Add(cpu, mem)
	n.Mul(n, s)
	c.Status = ClusterPriced
	c.Amount = roundDiv(n, big.NewInt(3_600_000*gibBytes))
	return c
}

// roundDiv divides n by a positive d, rounded half away from zero.
func roundDiv(n, d *big.Int) Micros {
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	if r.Abs(r).Lsh(r, 1).Cmp(d) >= 0 {
		q.Add(q, big.NewInt(int64(n.Sign())))
	}
	return Micros(q.Int64())
}

// Sum adds costs: model lines merged by model, sorted by decreasing amount then model, cluster status as in design D10.
func Sum(costs []Cost) Cost {
	s := Cost{Cluster: ClusterCost{Status: ClusterNoReservation}}
	at := map[string]int{}
	for _, c := range costs {
		for _, l := range c.Models {
			i, ok := at[l.Model]
			if !ok {
				at[l.Model] = len(s.Models)
				s.Models = append(s.Models, l)
				continue
			}
			m := &s.Models[i]
			m.Tokens += l.Tokens
			m.Amount += l.Amount
			m.Estimated = m.Estimated || l.Estimated
			if l.Priced && !m.Priced {
				m.Label, m.Priced = l.Label, true
			}
		}
		s.ModelAmount += c.ModelAmount
		s.Cluster.Amount += c.Cluster.Amount
		s.Total += c.Total
		s.Tokens += c.Tokens
		s.UnpricedTokens += c.UnpricedTokens
		s.Runs += c.Runs
		s.Estimated = s.Estimated || c.Estimated
		s.Cluster.Ongoing = s.Cluster.Ongoing || c.Cluster.Ongoing
		if c.Cluster.Status == ClusterPriced || (c.Cluster.Status == ClusterNoRate && s.Cluster.Status == ClusterNoReservation) {
			s.Cluster.Status = c.Cluster.Status
		}
	}
	slices.SortStableFunc(s.Models, func(a, b ModelLine) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.Model, b.Model))
	})
	return s
}
