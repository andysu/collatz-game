package progress

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/ledger"
)

// RandomOptions set the random search of a full report.
type RandomOptions struct {
	Seed        uint64           // seed of the search, separate from the world
	Submissions uint64           // evaluations of the world, split evenly among the buckets with records
	Cap         int              // if positive, the most evaluations of the search in one bucket; 0: no limit
	Evaluator   evaluator.Config // the rules of the world's evaluator
}

// Full returns the report with a random search in every bucket that has a
// niche without a known maximum. The search draws odd numbers uniformly
// among those with the bit lengths of the bucket and gives them to a fresh
// evaluator with the world's rules: it gets the same share of the world's
// evaluations that each bucket with records would get if the world had split
// them evenly (at most Cap, if set). Cancelling ctx stops it with ctx.Err().
func Full(ctx context.Context, in Input, opt RandomOptions) (Report, error) {
	r, err := Short(in)
	if err != nil {
		return Report{}, err
	}
	if opt.Cap < 0 {
		return Report{}, fmt.Errorf("progress: the random cap must not be negative")
	}
	if err := opt.Evaluator.Validate(); err != nil {
		return Report{}, err
	}
	var buckets, compared []uint
	for _, n := range r.Niches {
		if !slices.Contains(buckets, n.Bucket) {
			buckets = append(buckets, n.Bucket)
		}
		if n.Max == "" && !slices.Contains(compared, n.Bucket) {
			compared = append(compared, n.Bucket)
		}
	}
	info := RandomInfo{Seed: opt.Seed, Submissions: opt.Submissions, Buckets: len(buckets), Cap: opt.Cap}
	if len(buckets) > 0 {
		per := (opt.Submissions + uint64(len(buckets)) - 1) / uint64(len(buckets))
		info.PerBucket = int(per)
		if opt.Cap > 0 && per > uint64(opt.Cap) {
			info.PerBucket, info.Capped = opt.Cap, true
		}
	}
	r.Random = &info

	best := make([]*evaluator.Evaluator, len(compared))
	errs := make([]error, len(compared))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := range next {
				if ctx.Err() == nil {
					best[i], errs[i] = search(ctx, compared[i], in.BucketBits, info.PerBucket, opt)
				}
			}
		})
	}
	for i := range compared {
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	for _, err := range errs {
		if err != nil {
			return Report{}, err
		}
	}
	for i := range r.Niches {
		n := &r.Niches[i]
		k := slices.Index(compared, n.Bucket)
		if n.Max != "" || k < 0 {
			continue
		}
		rnd := &Random{Evaluations: info.PerBucket}
		if b, ok := best[k].Best(evaluator.Niche{Metric: ledger.Metric(n.Metric), Bucket: n.Bucket}); ok {
			rnd.Best, rnd.BestStart = b.Value, b.Start.String()
			q, c, err := quotient(ledger.Metric(n.Metric), n.Record, b.Value)
			if err != nil {
				return Report{}, err
			}
			rnd.Advantage, rnd.Beats = q, c > 0
		} else {
			rnd.Beats = true
		}
		n.Random = rnd
	}
	return r, nil
}

// search gives count random odd numbers of the bucket to a fresh evaluator.
// The stream depends only on the seed and the bucket. Cancelling ctx stops
// it between numbers.
func search(ctx context.Context, bucket, width uint, count int, opt RandomOptions) (*evaluator.Evaluator, error) {
	ev, err := evaluator.New(opt.Evaluator, ledger.NewWriter(io.Discard, nil), func() time.Time { return time.Unix(0, 0).UTC() }, nil)
	if err != nil {
		return nil, err
	}
	lo, hi := bitRange(bucket, width)
	lo = max(lo, 1)
	if hi < 2 {
		return ev, nil // only n = 1, which has no values
	}
	h := sha256.Sum256(binary.LittleEndian.AppendUint64([]byte("CALprogress1"), opt.Seed))
	rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), uint64(bucket)))
	from := new(big.Int).Lsh(big.NewInt(1), uint(lo-1)) // [from, 2^hi)
	span := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(hi)), from)
	for range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := new(big.Int).Add(from, uniform(rng, span))
		n.SetBit(n, 0, 1)
		if _, err := ev.Evaluate(evaluator.Submission{N: n, Organism: searcher}); err != nil {
			return nil, fmt.Errorf("progress: random search: %w", err)
		}
	}
	return ev, nil
}

// searcher is the provenance of the records of the random search, which
// stay in memory: the ledger requires one.
var searcher = ledger.Provenance{OrganismID: "random-search", GenomeHash: "none"}

// uniform returns a uniform number in [0, n), n > 0.
func uniform(rng *rand.Rand, n *big.Int) *big.Int {
	bits := n.BitLen()
	buf := make([]byte, (bits+7)/8)
	for {
		for i := range buf {
			buf[i] = byte(rng.Uint32())
		}
		if r := bits % 8; r != 0 {
			buf[0] &= byte(1<<r - 1)
		}
		x := new(big.Int).SetBytes(buf)
		if x.Cmp(n) < 0 {
			return x
		}
	}
}

// quotient returns a / b of two values of metric and their exact
// comparison (the quotient may round to 1 for different values).
func quotient(m ledger.Metric, a, b string) (float64, int, error) {
	x, ok1 := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	if !ok1 || !ok2 || y.Sign() <= 0 {
		return 0, 0, fmt.Errorf("progress: %s values %q and %q", m, a, b)
	}
	q, _ := new(big.Rat).Quo(x, y).Float64()
	return q, x.Cmp(y), nil
}
