package sysfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/skip"
	"github.com/katbyte/sas-exporter/lib/smp"
)

// expanderAsking gathers what each expander below one card says of itself as its tree is gone through.
type expanderAsking struct {
	k       *Kernel
	events  []poll.PhyEvent
	faults  []poll.SelfConfig
	notices []poll.Broadcast
	// failed is the first few questions that were not answered and more how many others there were, and quiet says one took so long over it that
	// nothing more is asked this round
	failed []error
	more   int
	quiet  bool
}

// fail notes a question that was not answered, by name for the first few and by number after.
func (x *expanderAsking) fail(err error) {
	if len(x.failed) < most {
		x.failed = append(x.failed, err)

		return
	}

	x.more++
}

// unread is the questions that were not answered, each as an error of its own.
func (x *expanderAsking) unread() []error {
	if x.more == 0 {
		return x.failed
	}

	return append(slices.Clone(x.failed), fmt.Errorf("and %d more", x.more))
}

// below asks each expander below one card or expander what is asked for. The first that cannot be asked at all stops the rest being asked, and is
// the error.
func (x *expanderAsking) below(ctx context.Context, n *node) error {
	for i := range n.ports {
		for j := range n.ports[i].expanders {
			below := &n.ports[i].expanders[j]
			if err := x.expander(ctx, below); err != nil {
				return err
			}
			if err := x.below(ctx, below); err != nil {
				return err
			}
		}
	}

	return nil
}

// expander asks one expander what is asked for: what it counts on each of its phys, the faults it has recorded and the notices it has sent.
func (x *expanderAsking) expander(ctx context.Context, n *node) error {
	if x.quiet {
		return nil
	}

	e, err := x.k.expander(n)
	if err != nil {
		x.fail(fmt.Errorf("%s: %w", n.name, err))

		return nil
	}

	x.k.mu.Lock()
	silent := x.k.silent[e.SASAddress]
	x.k.mu.Unlock()
	if silent {
		return nil
	}

	if !x.k.skip.Has(skip.ExpanderPhyEvents) {
		for _, name := range n.phys {
			number, err := strconv.Atoi(name[strings.LastIndex(name, ":")+1:])
			if err != nil {
				continue
			}

			question := smp.PhyEvents(number)
			sent, err := x.ask(ctx, n.name, e.SASAddress, "phy "+strconv.Itoa(number)+"'s events", question)
			if err != nil {
				return err
			}
			if sent == nil {
				continue
			}

			phy, events, err := smp.ReadPhyEvents(sent)
			if errors.Is(err, smp.ErrNone) {
				x.none(e.SASAddress, question)

				continue
			}
			if err != nil {
				x.fail(fmt.Errorf("%s: phy %d: %w", n.name, number, err))

				continue
			}
			for _, event := range events {
				x.events = append(x.events, poll.PhyEvent{Expander: n.name, Phy: phy, Name: event.Name, Kind: event.Kind, Value: event.Value})
			}
		}
	}

	if !x.k.skip.Has(skip.ExpanderSelfConfig) {
		sent, err := x.ask(ctx, n.name, e.SASAddress, "the faults it has recorded", smp.SelfConfig())
		if err != nil {
			return err
		}
		if sent != nil {
			if f, err := smp.ReadSelfConfig(sent); err != nil {
				x.fail(fmt.Errorf("%s: %w", n.name, err))
			} else {
				x.faults = append(x.faults, poll.SelfConfig{Expander: n.name, Recorded: f.Recorded, Latest: f.Latest})
			}
		}
	}

	if !x.k.skip.Has(skip.ExpanderBroadcasts) {
		for _, kind := range smp.BroadcastKinds {
			sent, err := x.ask(ctx, n.name, e.SASAddress, "the notices it has sent", smp.Broadcasts(kind))
			if err != nil {
				return err
			}
			if sent == nil {
				continue
			}

			notices, err := smp.ReadBroadcasts(sent)
			if err != nil {
				x.fail(fmt.Errorf("%s: %w", n.name, err))

				continue
			}
			for _, b := range notices {
				x.notices = append(x.notices, poll.Broadcast{Expander: n.name, Kind: b.Kind, Phy: b.Phy, Reason: b.Reason, Count: b.Count})
			}
		}
	}

	return nil
}

// none notes an expander at that address has no answer to a question, which it is not asked again.
func (x *expanderAsking) none(at string, question []byte) {
	x.k.mu.Lock()
	x.k.none[at+"\x00"+string(question)] = true
	x.k.mu.Unlock()
}

// ask asks one expander one question, and gives its answer, or nothing when it did not give one. An expander that says it has no answer to the
// question is not asked it again. One that takes seconds to fail is the last asked this round and is not asked again, as the card's driver resets
// the card over an expander that does not answer. The error is only for what stops every expander being asked: being kept out, or stopped.
func (x *expanderAsking) ask(ctx context.Context, expander, at, what string, question []byte) ([]byte, error) {
	key := at + "\x00" + string(question)
	x.k.mu.Lock()
	none := x.k.none[key]
	x.k.mu.Unlock()
	if x.quiet || none {
		return nil, nil
	}

	start := time.Now()
	sent, err := x.k.devices.SMP(ctx, expander, question)
	took := time.Since(start)

	// an expander that has no such phy, or does not know the question, says so in its answer
	if result := smp.Result(sent); err == nil && errors.Is(result, smp.ErrNone) {
		err = result
	}

	switch {
	case err == nil:
		return sent, nil
	case errors.Is(err, smp.ErrNone):
		x.none(at, question)
	case kept(err) || ctx.Err() != nil:
		return nil, err
	case took >= slow:
		x.quiet = true
		x.k.mu.Lock()
		x.k.silent[at] = true
		x.k.mu.Unlock()
		x.fail(fmt.Errorf("%s took %s and failed to say %s, so no more expanders were asked this round and it is not asked again: %w", expander, took.Round(time.Millisecond), what, err))
	default:
		x.fail(fmt.Errorf("%s: %s: %w", expander, what, err))
	}

	return nil, nil
}
