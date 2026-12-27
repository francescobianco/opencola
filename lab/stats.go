package lab

import (
	"math"
	"math/rand"
	"sort"
)

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	if n := len(s); n%2 == 0 {
		return (s[n/2-1] + s[n/2]) / 2
	}
	return s[len(s)/2]
}

// wilson is the 95% confidence interval of a proportion k/n. k may be
// fractional (a sum of per-problem accuracies).
func wilson(k, n float64) (lo, hi float64) {
	if n == 0 {
		return 0, 1
	}
	const z = 1.96
	p := k / n
	d := 1 + z*z/n
	mid := (p + z*z/(2*n)) / d
	half := z / d * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	return max(0, mid-half), min(1, mid+half)
}

// ratioCI is mean(b)/mean(a) with its 95% bootstrap interval. The values are
// one per problem: trials of the same problem are not independent.
func ratioCI(a, b []float64, seed int64) (ratio, lo, hi float64) {
	ratio = mean(b) / mean(a)
	rng := rand.New(rand.NewSource(seed))
	draw := func(xs []float64) float64 {
		var s float64
		for range xs {
			s += xs[rng.Intn(len(xs))]
		}
		return s / float64(len(xs))
	}
	rs := make([]float64, 4000)
	for i := range rs {
		rs[i] = draw(b) / draw(a)
	}
	sort.Float64s(rs)
	return ratio, rs[len(rs)*25/1000], rs[len(rs)*975/1000]
}
