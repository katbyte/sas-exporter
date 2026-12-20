// Package skip is the parts of what sas-exporter reports that can be left out, by the names the settings give them. A part left out is not asked
// for either, so leaving out one that costs a card or an enclosure a question saves the question too. The extras are parts left out unless turned
// on.
package skip

import (
	"fmt"
	"slices"
	"strings"
)

// Part is one part of what is reported, by the name the settings give it.
type Part string

// The parts, each a family of readings or the questions behind some of them.
const (
	// Poll is how the asking goes: how often each round runs, how long it took, when it last read everything and how often it failed. Nothing is
	// asked for it, so leaving it out saves only the page.
	Poll Part = "poll"
	// Cards is what the kernel says of each card: its model, versions, restarts, own link and how busy it is. Whether it is up is always reported.
	Cards Part = "cards"
	// Expanders is what each expander is, and how often anything about it has changed.
	Expanders Part = "expanders"
	// Phys is everything about each lane: its link, its speeds, its errors, how often it has changed and which connector it is wired to.
	Phys Part = "phys"
	// PhyErrors is a lane's error counts alone, each of which the kernel fetches from the card or an expander as it is read.
	PhyErrors Part = "phy-errors"
	// LinkChanges is how often each lane's link and each expander has changed, which takes about a hundred questions of each card a round.
	LinkChanges Part = "link-changes"
	// Devices is each disk.
	Devices Part = "devices"
	// DevicePower is each disk's power state, which takes root and one question of each disk a round, answered without waking it.
	DevicePower Part = "device-power"
	// Enclosures is everything about each enclosure: what it is, its slots, and what it measures of itself.
	Enclosures Part = "enclosures"
	// Slots is each enclosure's slots, each of which has the kernel fetch the enclosure's whole status page as it is read.
	Slots Part = "slots"
	// CardSensors is everything asked of a card itself, which takes root: its temperature, speed, power, connectors and link changes.
	CardSensors Part = "card-sensors"
	// EnclosureSensors is everything asked of an enclosure itself, which takes root: its fans, power supplies, sensors, limits and lanes.
	EnclosureSensors Part = "enclosure-sensors"
)

// The extras, each left out unless turned on: each asks the hardware more, or says what few want to know.
const (
	// CardPCIeErrors is the errors each card has counted on its own link to the machine.
	CardPCIeErrors Part = "card-pcie-errors"
	// CardTemperatureLimits is the temperatures the card warns at, and what its other sensors read, which takes root.
	CardTemperatureLimits Part = "card-temperature-limits"
	// CardRefusedDevices is the devices each card keeps from the kernel and why, which takes root and one question of the card for each device.
	CardRefusedDevices Part = "card-refused-devices"
	// ExpanderPhyEvents is everything each expander counts on each lane, which takes root and one question of the expander for each lane a round.
	ExpanderPhyEvents Part = "expander-phy-events"
	// ExpanderSelfConfig is the faults each expander has recorded in finding what is wired to it, which takes root.
	ExpanderSelfConfig Part = "expander-self-config"
	// ExpanderBroadcasts is the notices of change each expander has sent, by kind, which takes root.
	ExpanderBroadcasts Part = "expander-broadcasts"
	// DeviceDetails is each disk's size, speed, block sizes and caches.
	DeviceDetails Part = "device-details"
	// DeviceProgress is how far a disk is through a self-test, a format or an erase, from the answer its power state comes in.
	DeviceProgress Part = "device-progress"
	// DevicePowerSettings is which power states each disk has, which of its timers are on and how long it takes to come back from each, which
	// takes root and two questions of each disk a round.
	DevicePowerSettings Part = "device-power-settings"
	// DevicePowerCounts is how many times each disk has gone into each power state, which takes root.
	DevicePowerCounts Part = "device-power-counts"
	// DeviceCycles is how many times each disk has started and stopped and parked its heads, against what it is made for, which takes root.
	DeviceCycles Part = "device-cycles"
	// DeviceErrors is each disk's own error counts, the bad blocks it has found since it was made, and whether it expects to fail, which takes root
	// and six questions of each disk a round.
	DeviceErrors Part = "device-errors"
	// DeviceWear is how much of a solid state disk's life is used, which takes root.
	DeviceWear Part = "device-wear"
	// DeviceLinks is the error counts of each disk's end of its links, which takes root.
	DeviceLinks Part = "device-links"
	// EnclosureCommands is how many commands each enclosure's processor has had, failed and not answered.
	EnclosureCommands Part = "enclosure-commands"
	// SlotMarks is what each enclosure says of each slot that the kernel does not pass on, which takes root.
	SlotMarks Part = "slot-marks"
	// EnclosurePages is the pages each enclosure has, its help text, its maker's string, its nickname and the state of its firmware, which takes
	// root.
	EnclosurePages Part = "enclosure-pages"
)

// Parts is every part that is on unless left out, in the order they are listed.
var Parts = []Part{Poll, Cards, Expanders, Phys, PhyErrors, LinkChanges, Devices, DevicePower, Enclosures, Slots, CardSensors, EnclosureSensors}

// Extras is every part that is left out unless turned on, in the order they are listed.
var Extras = []Part{CardPCIeErrors, CardTemperatureLimits, CardRefusedDevices, ExpanderPhyEvents, ExpanderSelfConfig, ExpanderBroadcasts, DeviceDetails, DeviceProgress, DevicePowerSettings, DevicePowerCounts, DeviceCycles, DeviceErrors, DeviceWear, DeviceLinks, EnclosureCommands, SlotMarks, EnclosurePages}

// all is every part and every extra.
var all = slices.Concat(Parts, Extras)

// DiskPages is the extras that ask each disk for a page of what it says of itself, and ExpanderQuestions those that ask each expander.
var (
	DiskPages         = []Part{DevicePowerSettings, DevicePowerCounts, DeviceCycles, DeviceErrors, DeviceWear, DeviceLinks}
	ExpanderQuestions = []Part{ExpanderPhyEvents, ExpanderSelfConfig, ExpanderBroadcasts}
)

// within is the parts each part includes, which leaving it out leaves out too.
var within = map[Part][]Part{
	Cards:            {CardPCIeErrors},
	Expanders:        {ExpanderPhyEvents, ExpanderSelfConfig, ExpanderBroadcasts},
	Phys:             {PhyErrors, LinkChanges, ExpanderPhyEvents},
	Devices:          {DevicePower, DeviceDetails, DeviceProgress, DevicePowerSettings, DevicePowerCounts, DeviceCycles, DeviceErrors, DeviceWear, DeviceLinks},
	Enclosures:       {Slots, EnclosureSensors, EnclosureCommands, SlotMarks, EnclosurePages},
	Slots:            {SlotMarks},
	CardSensors:      {LinkChanges, CardTemperatureLimits, CardRefusedDevices},
	EnclosureSensors: {SlotMarks, EnclosurePages},
}

// Set is the parts left out, and the extras turned on: true leaves a part out, and false turns an extra on. The empty set leaves nothing out and
// turns no extra on.
type Set map[Part]bool

// Everything is every part, with every extra turned on.
func Everything() Set {
	s := Set{}
	for _, extra := range Extras {
		s[extra] = false
	}

	return s
}

// Parse reads a list of parts to leave out, with a comma between: phy-errors,slots. A name that is no part is refused rather than left to leave
// nothing out unnoticed.
func Parse(list string) (Set, error) {
	s := Set{}
	for named := range strings.SplitSeq(list, ",") {
		part := Part(strings.ToLower(strings.TrimSpace(named)))
		if part == "" {
			continue
		}
		if !slices.Contains(all, part) {
			return nil, fmt.Errorf("%q is not one of the parts: %s", named, s.list(all))
		}

		s[part] = true
	}

	return s, nil
}

// AllBut reads a list of the only parts to ask about, as --metrics gives it, into the parts that leaves out: every other, keeping what is within
// those named and what they are within, since a lane's errors cannot be read without the lane. An extra named is turned on. Nothing named leaves
// nothing out.
func AllBut(list string) (Set, error) {
	named, err := Parse(list)
	if err != nil || len(named) == 0 {
		return Set{}, err
	}

	s := Set{}
	for _, part := range Parts {
		if !named.Has(part) && !named.within(part) {
			s[part] = true
		}
	}
	for _, extra := range Extras {
		if named[extra] {
			s[extra] = false
		}
	}

	return s, nil
}

// TurnOn reads a list of extras to turn on, as --extra gives it: all turns on every one. A part that is not an extra is refused, as it is on
// already.
func TurnOn(list string) (Set, error) {
	if strings.EqualFold(strings.TrimSpace(list), "all") {
		return Everything(), nil
	}

	named, err := Parse(list)
	if err != nil {
		return nil, err
	}

	s := Set{}
	for part := range named {
		if !slices.Contains(Extras, part) {
			return nil, fmt.Errorf("%q is on unless left out, and not one of the extras: %s", part, s.list(Extras))
		}

		s[part] = false
	}

	return s, nil
}

// within says whether a part named is within this one.
func (s Set) within(part Part) bool {
	return slices.ContainsFunc(within[part], func(inner Part) bool { return s[inner] })
}

// Has says whether a part is left out: named, within one that is, or an extra not turned on.
func (s Set) Has(part Part) bool {
	if s[part] {
		return true
	}

	for outer, inner := range within {
		if s[outer] && slices.Contains(inner, part) {
			return true
		}
	}

	_, on := s[part]

	return !on && slices.Contains(Extras, part)
}

// Any says whether any of those parts is on.
func (s Set) Any(parts []Part) bool {
	return slices.ContainsFunc(parts, func(part Part) bool { return !s.Has(part) })
}

// String is the parts left out that are on unless left out, as a list the settings would take.
func (s Set) String() string {
	var named []Part
	for _, part := range Parts {
		if s[part] {
			named = append(named, part)
		}
	}

	return s.list(named)
}

// On is the extras turned on and not left out, as a list the settings would take.
func (s Set) On() string {
	var named []Part
	for _, extra := range Extras {
		if !s.Has(extra) {
			named = append(named, extra)
		}
	}

	return s.list(named)
}

func (Set) list(parts []Part) string {
	names := make([]string, 0, len(parts))
	for _, part := range parts {
		names = append(names, string(part))
	}

	return strings.Join(names, ", ")
}
