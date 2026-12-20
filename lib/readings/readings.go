// Package readings is what the poller knows of each SAS card, as Prometheus readings for a metrics page to hold.
package readings

import (
	"fmt"
	"strconv"

	"github.com/katbyte/go-kt/pointer"
	"github.com/katbyte/go-kt/prometheus/metrics"
	"github.com/katbyte/sas-exporter/lib/mpt"
	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/scsi"
	"github.com/katbyte/sas-exporter/lib/skip"
	"github.com/katbyte/sas-exporter/lib/smp"
	"github.com/prometheus/client_golang/prometheus"
)

// Namespace starts every reading's name.
const Namespace = "sas"

// cardLabel says which card a reading hangs off, by what the card goes by: its model, or the name chosen for it.
const cardLabel = "card"

// The labels that say where on a card a thing is, and which disk it is.
const (
	expanderLabel  = "expander"
	phyLabel       = "phy"
	enclosureLabel = "enclosure"
	slotLabel      = "slot"
	serialLabel    = "serial"
	diskLabel      = "disk"
	typeLabel      = "type"
	elementLabel   = "element"
)

// The words for how an enclosure sums itself up, as the condition label has them.
const (
	conditionInfo          = "info"
	conditionNonCritical   = "non_critical"
	conditionCritical      = "critical"
	conditionUnrecoverable = "unrecoverable"
)

// The limits an enclosure holds a sensor to, as the limit label names them.
const (
	limitHighCritical = "high_critical"
	limitHighWarning  = "high_warning"
	limitLowWarning   = "low_warning"
	limitLowCritical  = "low_critical"
)

// The kinds of sensor an enclosure holds to limits, as the type label names them.
const (
	temperatureSensor = "temperature_sensor"
	voltageSensor     = "voltage_sensor"
	currentSensor     = "current_sensor"
)

// The kinds of error a phy counts, as the error label names them.
const (
	invalidDword     = "invalid_dword"
	runningDisparity = "running_disparity"
	lossOfDwordSync  = "loss_of_dword_sync"
	phyResetProblem  = "phy_reset_problem"
)

// list is every reading the page can hold, each with the card's label first.
var list = metrics.NewList(Namespace, cardLabel)

// reading describes one reading of a card; labels are the ones it has beside the card's.
func reading(name, help string, labels ...string) *prometheus.Desc {
	return list.Reading(name, help, labels...)
}

var (
	up               = reading("card_up", "Whether the kernel had the card and had it in service the last time it was asked (1) or not (0).")
	cardInfo         = reading("card_info", "Always 1, with the card's model, the versions of its firmware, its BIOS and its driver, its SAS address, and the kernel's name for it today, which is the number its expanders and enclosures are named with. Then its serial number, part number and chip, the versions of the settings it keeps (nvdata) and came with (nvdata_default), and of the language it and its driver speak (mpi).", "model", "firmware", "bios", "driver", "driver_version", "sas_address", "scsi_host", serialLabel, "assembly", "chip", "nvdata", "nvdata_default", "mpi")
	cardResets       = reading("card_resets_total", "How many times the card's firmware has been restarted since its driver loaded.")
	cardInFlight     = reading("card_commands_in_flight", "Commands the kernel had sent the card that had not come back, at the moment the card was last asked: a glimpse once a links interval, so it shows a card that stays busy and not a burst.")
	cardQueue        = reading("card_commands_in_flight_limit", "The most commands the kernel will have out with the card at once: in flight near this for long is a card given more than it can take.")
	cardTemperature  = reading("card_temperature_celsius", "The card's own temperature, by where on the card it is taken: chip for its processor, board for the card around it.", "sensor")
	cardSpeed        = reading("card_speed_ratio", "How fast the card's processor runs, as a share of its full speed: below 1 is a card that has slowed itself, to keep cool or to save power.")
	cardPowerMode    = reading("card_power_mode", "Always 1 for the power mode the card says it is in, full, reduced or standby, and 0 for the others.", "mode")
	cardSlotSpeed    = reading("card_pcie_link_speed_gigatransfers_per_second", "The speed of each lane of the card's own link to the machine, in gigatransfers a second: 16 is PCIe 4.0, 8 is 3.0.")
	cardSlotMaxSpeed = reading("card_pcie_maximum_link_speed_gigatransfers_per_second", "The fastest each lane of the card's own link to the machine could be: a link slower than this is a card in a slower slot than it was made for.")
	cardSlotWidth    = reading("card_pcie_link_width", "How many lanes the card's own link to the machine came up with.")
	cardSlotMaxWidth = reading("card_pcie_maximum_link_width", "How many lanes the card's own link to the machine could have: a link narrower than this is a card in a narrower slot, or not seated.")

	expanderChanges = reading("expander_changes_total", "How many times anything about the expander has changed, a link of its or what is beyond one, as the card counts. The card keeps sixteen bits of it.", expanderLabel)
	expanderInfo    = reading("expander_info", "Always 1, with the expander's maker, product and revision, its SAS address, which stays the same when the kernel's name for the expander changes, and the chip it is built on by its maker, number and revision.", expanderLabel, "vendor", "product", "revision", "sas_address", "chip_vendor", "chip", "chip_revision")

	phyInfo      = reading("phy_info", "Always 1, with what is on the other end of the phy's link: device for a disk or an enclosure's own processor, expander for a further expander, upstream for the way back to the card, none for nothing the kernel lists.", expanderLabel, phyLabel, "attached")
	phyLinkState = reading("phy_link_state", "Always 1, with what the phy says of its link: up, down, disabled, failed when the two ends could not agree a speed, spinup_hold for a disk waiting to be told to spin up, or other.", expanderLabel, phyLabel, "state")
	phyRate      = reading("phy_link_rate_gigabits_per_second", "The speed the phy's link came up at, in gigabits a second: 12, 6, 3 or 1.5 for SAS, and 0 with no link.", expanderLabel, phyLabel)
	phyMaximum   = reading("phy_maximum_link_rate_gigabits_per_second", "The most the phy is set to offer, in gigabits a second: a link slower than both its ends offer has been held back by something between them.", expanderLabel, phyLabel)
	phyMinimum   = reading("phy_minimum_link_rate_gigabits_per_second", "The least the phy is set to offer, in gigabits a second: a link that cannot come up at this or faster does not come up at all.", expanderLabel, phyLabel)
	phyHWMaximum = reading("phy_hardware_maximum_link_rate_gigabits_per_second", "The most the phy can do, in gigabits a second: one set to offer less than this has been held back on purpose.", expanderLabel, phyLabel)
	phyHWMinimum = reading("phy_hardware_minimum_link_rate_gigabits_per_second", "The least the phy can do, in gigabits a second.", expanderLabel, phyLabel)
	phyConnector = reading("phy_connector_info", "Always 1, with the connector the phy is wired to: on a backplane as its enclosure names it, ConnectorA for a cable's and Drive Connector 05 for a slot's; on the card as printed beside it, C0.0, with no expander or enclosure.", expanderLabel, phyLabel, enclosureLabel, "connector")
	phyChanges   = reading("phy_link_changes_total", "How many times the phy's link has changed, dropped, come back or come back at another speed, as the card counts. The card keeps eight bits of it, so it goes round to 0 after 255, which a rate reads as a restart.", expanderLabel, phyLabel)
	phyErrors    = reading("phy_errors_total", "Errors the phy has counted on its link since it was last reset, by kind: invalid_dword, running_disparity, loss_of_dword_sync and phy_reset_problem. One that keeps growing is a cable, a connector or a slot going bad.", expanderLabel, phyLabel, "error")

	deviceInfo      = reading("device_info", "Always 1, with what the device is and where: its world wide name, maker, model and firmware, its SAS address, the kernel's own name for it, the phy its link is on, the enclosure and slot it sits in, and whether it is a sas or a sata disk.", serialLabel, diskLabel, "wwn", "vendor", "model", "revision", "sas_address", "scsi_address", expanderLabel, phyLabel, enclosureLabel, slotLabel, "protocol")
	deviceState     = reading("device_state", "Always 1, with what the kernel says the device is doing: running, or blocked, offline, transport_offline and the like for one it has stopped sending to.", serialLabel, diskLabel, "state")
	deviceSent      = reading("device_commands_total", "Commands the kernel has sent the device since it appeared.", serialLabel, diskLabel)
	deviceCompleted = reading("device_commands_completed_total", "Commands the device has answered since it appeared, well or badly: fewer than were sent, for long, is a command stuck with the device.", serialLabel, diskLabel)
	deviceErrors    = reading("device_command_errors_total", "Commands the device answered with anything but success since it appeared. A question it merely declines counts as well as a fault, so watch for one disk growing faster than its neighbours.", serialLabel, diskLabel)
	deviceTimeouts  = reading("device_command_timeouts_total", "Commands the device never answered since it appeared.", serialLabel, diskLabel)
	deviceQueue     = reading("device_queue_depth", "The most commands the kernel will have out with the device at once: sent less completed near this for long is a disk given more than it can take.", serialLabel, diskLabel)
	devicePower     = reading("device_power_state", "Always 1, with the power state the disk says it is in, asked in a way that does not wake it: active, idle, idle_b, idle_c with its platters slowed, standby_y, standby with them stopped, stopped for one told to stop, starting, spinup_hold for one waiting to be let spin up, low_power for one that does not say which, or other. by is what put it there: timer for its own, or command.", serialLabel, diskLabel, "state", "by")
	deviceTimeout   = reading("device_timeout_seconds", "How long the kernel waits for the device to answer a command before giving up on it and trying to get it back.", serialLabel, diskLabel)

	enclosureInfo  = reading("enclosure_info", "Always 1, with the enclosure's maker, product and revision, the expander it speaks through, its own identifier, which stays the same when the kernel's name for the enclosure changes, and what its maker put in the part of its description left to it: a Supermicro backplane's firmware version.", enclosureLabel, "vendor", "product", "revision", "id", expanderLabel, "vendor_specific")
	enclosureSlots = reading("enclosure_slots", "How many slots the enclosure has.", enclosureLabel)
	slotStatus     = reading("enclosure_slot_status", "Always 1, with what the enclosure says of the slot: ok, not_installed for an empty one, or critical, non_critical, unrecoverable, unavailable, unknown and unsupported.", enclosureLabel, slotLabel, "status")
	slotFault      = reading("enclosure_slot_fault", "Whether the slot's fault light is asked for or the enclosure senses a fault there (1) or not (0).", enclosureLabel, slotLabel)
	slotLocate     = reading("enclosure_slot_locate", "Whether the slot's locate light is on (1) or not (0).", enclosureLabel, slotLabel)
	slotPowered    = reading("enclosure_slot_powered", "Whether the enclosure has power to the slot (1) or has turned it off (0).", enclosureLabel, slotLabel)

	enclosureCondition = reading("enclosure_condition", "Whether the enclosure says something in it is in that condition (1) or not (0): info, non_critical, critical or unrecoverable.", enclosureLabel, "condition")
	elementStatus      = reading("enclosure_element_status", "Always 1, with what the enclosure says of one of the things in it that is not a slot: a fan, a power supply, a sensor, a connector. ok, not_installed, critical and the rest are as for a slot.", enclosureLabel, typeLabel, elementLabel, "status")
	elementFault       = reading("enclosure_element_fault", "Whether the enclosure reports the thing as failed (1) or not (0).", enclosureLabel, typeLabel, elementLabel)
	elementPredicted   = reading("enclosure_element_predicted_failure", "Whether the enclosure expects the thing to fail (1) or not (0).", enclosureLabel, typeLabel, elementLabel)
	elementLocate      = reading("enclosure_element_locate", "Whether the thing's locate light is on (1) or not (0), for the kinds of thing that have one.", enclosureLabel, typeLabel, elementLabel)
	fanSpeed           = reading("enclosure_fan_speed_rpm", "How fast a fan the enclosure watches is turning, in turns a minute.", enclosureLabel, elementLabel)
	temperature        = reading("enclosure_temperature_celsius", "What one of the enclosure's temperature sensors reads.", enclosureLabel, elementLabel)
	temperatureLimit   = reading("enclosure_temperature_limit_celsius", "A limit the enclosure holds one of its temperature sensors to, by which: high_critical, high_warning, low_warning or low_critical.", enclosureLabel, elementLabel, "limit")
	voltage            = reading("enclosure_voltage_volts", "What one of the enclosure's voltage sensors reads.", enclosureLabel, elementLabel)
	voltageLimit       = reading("enclosure_voltage_limit_ratio", "A limit the enclosure holds one of its voltage sensors to, as a share of what the sensor should read, which the enclosure does not say: 0.15 is 15% above it and -0.15 15% below. By which: high_critical, high_warning, low_warning or low_critical.", enclosureLabel, elementLabel, "limit")
	current            = reading("enclosure_current_amperes", "What one of the enclosure's current sensors reads.", enclosureLabel, elementLabel)
	currentLimit       = reading("enclosure_current_limit_ratio", "A limit the enclosure holds one of its current sensors to, as a share above what the sensor should read, which the enclosure does not say: 0.15 is 15% above it. By which: high_critical or high_warning.", enclosureLabel, elementLabel, "limit")
	supplyProblem      = reading("enclosure_power_supply_problem", "Whether a power supply is in that particular trouble (1) or not (0): ac_fail, dc_fail, dc_overvoltage, dc_undervoltage, dc_overcurrent, overtemperature_fail, temperature_warning or off.", enclosureLabel, elementLabel, "problem")
)

// The extras, each on the page only when turned on.
var (
	cardPCIeErrors        = reading("card_pcie_errors_total", "Errors the card has counted on its own link to the machine since the machine started, by how bad the kernel files them, correctable, nonfatal or fatal, and the kernel's name for each. Correctable ones that keep growing are a slot or a riser going bad.", "severity", "error")
	cardSensorTemperature = reading("card_sensor_temperature_celsius", "What each of the card's other temperature sensors reads, by the sensor's number, for a card that has any.", "sensor")
	cardSensorLimit       = reading("card_sensor_temperature_limit_celsius", "A temperature the card warns at for one of its other sensors, by the sensor's number and the limit's.", "sensor", "limit")
	cardDevices           = reading("card_devices", "How many disks and enclosure processors the card has found, whether it lets the kernel have them or not.")
	cardRefusedDevices    = reading("card_refused_devices", "How many devices the card has found and keeps from the kernel: 0 unless something is wrong.")
	cardRefusedDevice     = reading("card_refused_device_info", "Always 1, for each device the card keeps from the kernel, which is never in the kernel's own lists: its SAS address, the phy its link is on, and why, as sata_init_failed, sata_start_identification and the like for a SATA disk that failed to start, route_not_addressable, blocked, unauthorized or unsupported.", "sas_address", expanderLabel, phyLabel, "reason")

	expanderPhyEvents      = reading("expander_phy_events_total", "Everything the expander counts on one of its phys since the phy was last reset, by what is counted, as the expander names it: invalid_dword, received_error, sent_ssp_frame and so on.", expanderLabel, phyLabel, "event")
	expanderPhyPeak        = reading("expander_phy_event_peak", "The most of something the expander has seen at once on one of its phys, blocked_pathways say, since the phy was last reset.", expanderLabel, phyLabel, "event")
	expanderPhyPeakSeconds = reading("expander_phy_event_peak_seconds", "The longest something has taken on one of the expander's phys since the phy was last reset, in seconds: a wait to be let send, or a connection.", expanderLabel, phyLabel, "event")
	expanderFaults         = reading("expander_self_config_faults", "How many faults the expander holds from finding what is wired to it.", expanderLabel)
	expanderLatestFault    = reading("expander_self_config_latest_fault", "Always 1, with the latest fault the expander recorded in finding what is wired to it: lost_dword_sync, open_timeout and the like.", expanderLabel, "fault")
	expanderBroadcasts     = reading("expander_broadcasts_total", "Notices of change the expander has sent, by kind, change, ses, expander, asynchronous_event or zone_activate, the phy they came from, empty for none in particular, and the reason the expander gives. The expander keeps sixteen bits of each.", expanderLabel, "kind", phyLabel, "reason")

	deviceSize          = reading("device_size_bytes", "How many bytes the disk holds.", serialLabel, diskLabel)
	deviceRPM           = reading("device_rotation_rpm", "How fast the disk's platters turn, in turns a minute: 0 for a disk with none.", serialLabel, diskLabel)
	deviceLogicalBlock  = reading("device_logical_block_bytes", "The size of the blocks the disk is addressed in.", serialLabel, diskLabel)
	devicePhysicalBlock = reading("device_physical_block_bytes", "The size of the blocks the disk writes at once: bigger than the logical ones means a write of less is read and written again.", serialLabel, diskLabel)
	deviceWriteCache    = reading("device_write_cache_enabled", "Whether the disk's write cache is on (1) or not (0).", serialLabel, diskLabel)
	deviceReadCache     = reading("device_read_cache_enabled", "Whether the disk's read cache is on (1) or not (0).", serialLabel, diskLabel)

	deviceProgress = reading("device_operation_progress_ratio", "How far the disk is through something it is doing, as a share: self_test, format, sanitize, or operation for anything else. Not there when it is doing nothing.", serialLabel, diskLabel, "operation")

	deviceConditionSupported = reading("device_power_condition_supported", "Whether the disk has the power state (1) or not (0): idle, idle_b, idle_c, standby_y, standby or stopped.", serialLabel, diskLabel, "state")
	deviceConditionEnabled   = reading("device_power_condition_enabled", "Whether the disk's timer for the power state is on (1) or not (0).", serialLabel, diskLabel, "state")
	deviceConditionTimer     = reading("device_power_condition_timer_seconds", "How long the disk waits with nothing to do before going into the power state.", serialLabel, diskLabel, "state")
	deviceConditionRecovery  = reading("device_power_condition_recovery_seconds", "How long the disk says it takes to come back from the power state.", serialLabel, diskLabel, "state")
	devicePowerTransitions   = reading("device_power_transitions_total", "How many times the disk has gone into the power state since it was made: active, idle, idle_b, idle_c, standby or standby_y.", serialLabel, diskLabel, "state")

	deviceStartStop       = reading("device_start_stop_cycles_total", "How many times the disk has started and stopped its platters since it was made.", serialLabel, diskLabel)
	deviceStartStopLimit  = reading("device_start_stop_cycles_limit", "How many times the disk was made to start and stop its platters.", serialLabel, diskLabel)
	deviceLoadUnload      = reading("device_load_unload_cycles_total", "How many times the disk has parked its heads and taken them up again since it was made.", serialLabel, diskLabel)
	deviceLoadUnloadLimit = reading("device_load_unload_cycles_limit", "How many times the disk was made to park its heads.", serialLabel, diskLabel)

	deviceOwnErrors = reading("device_errors_total", "The disk's own count of errors, by what it was doing, read, write, verify or other, and how each went: corrected_at_once, corrected_with_delay, repeated, corrected, correction_runs or uncorrected. Uncorrected is data the disk could not give back.", serialLabel, diskLabel, "operation", "error")
	deviceBytes     = reading("device_bytes_total", "How many bytes the disk has read, written or verified, as it counts beside its errors.", serialLabel, diskLabel, "operation")
	deviceDefects   = reading("device_grown_defects", "How many bad blocks the disk has found and set aside since it was made. One that keeps growing is a disk going bad.", serialLabel, diskLabel)
	deviceFailing   = reading("device_predicted_failure", "Whether the disk expects to fail (1) or not (0).", serialLabel, diskLabel)
	deviceWear      = reading("device_wear_ratio", "How much of a solid state disk's life is used, as a share: 1 is all it was made for.", serialLabel, diskLabel)
	deviceLinkErrs  = reading("device_link_errors_total", "Errors the disk's own end of a link has counted, by the port and phy on the disk and kind, as for phy_errors_total. A link with errors at one end only points at that end.", serialLabel, diskLabel, "port", phyLabel, "error")

	enclosureSent      = reading("enclosure_commands_total", "Commands the kernel has sent the enclosure's own processor since it appeared.", enclosureLabel)
	enclosureCompleted = reading("enclosure_commands_completed_total", "Commands the enclosure's processor has answered since it appeared.", enclosureLabel)
	enclosureErrors    = reading("enclosure_command_errors_total", "Commands the enclosure's processor answered with anything but success since it appeared.", enclosureLabel)
	enclosureTimeouts  = reading("enclosure_command_timeouts_total", "Commands the enclosure's processor never answered since it appeared.", enclosureLabel)

	slotMark = reading("enclosure_slot_mark", "Whether the enclosure says that of the slot (1) or not (0): predicted_failure, disabled, swapped, do_not_remove, ready_to_insert, remove, fault_sensed, fault_requested, device_off, bypassed, and for a slot in an array ok, hot_spare, rebuilding and the like.", enclosureLabel, slotLabel, "mark")

	enclosurePage     = reading("enclosure_page_info", "Always 1 for each page the enclosure has, by its number.", enclosureLabel, "page")
	enclosureHelp     = reading("enclosure_help_info", "Always 1, with the enclosure's own words on itself, for it and each enclosure it speaks for.", enclosureLabel, "subenclosure", "text")
	enclosureString   = reading("enclosure_string_info", "Always 1, with what its maker has the enclosure say, for it and each enclosure it speaks for.", enclosureLabel, "subenclosure", "text")
	enclosureNickname = reading("enclosure_nickname_info", "Always 1, with the name the enclosure has been given, for it and each enclosure it speaks for.", enclosureLabel, "subenclosure", "nickname")
	enclosureFirmware = reading("enclosure_firmware_status", "Always 1, with the state of loading new firmware into the enclosure, for it and each enclosure it speaks for: none for nothing under way.", enclosureLabel, "subenclosure", "status")
)

// Source is where the cards' state comes from: the poller, or a test's own.
type Source interface {
	State() poll.State
}

// Readings writes what a source knows as readings. It asks the kernel nothing, so a scrape is answered from memory however slow a card is.
type Readings struct {
	source Source
	skip   skip.Set
}

// New is the readings of one machine's cards.
func New(source Source) *Readings {
	return &Readings{source: source}
}

// Skipping leaves those parts off the page. Whether a card is up, and how the asking is going, are always on it.
func (r *Readings) Skipping(parts skip.Set) *Readings {
	r.skip = parts

	return r
}

// Describe names every reading there can be.
func (*Readings) Describe(ch chan<- *prometheus.Desc) {
	list.Describe(ch)
}

// Collect writes every reading there is an answer for. A card that has never answered a question has no reading of it, which is not the same as a
// reading of zero.
func (r *Readings) Collect(ch chan<- prometheus.Metric) {
	s := r.source.State()
	for i := range s.Cards {
		card := &s.Cards[i]
		w := writer{metrics.NewWriter(ch, card.Called), r.skip}

		w.inService(card)
		if !r.skip.Has(skip.Cards) {
			w.card(card)
		}
		w.links(card)
		if !r.skip.Has(skip.Enclosures) {
			w.enclosures(card)
		}
		w.sensors(card)
	}
}

// writer writes one card's readings, each with the card's name on it. A thing written twice is written once: a kernel that listed the same phy
// twice would otherwise put two readings under one set of labels, and spoil the whole page.
type writer struct {
	*metrics.Writer
	skip skip.Set
}

// inService is whether the kernel has the card in service, once it has been asked. How the asking itself is going is go-kt's poller's to write.
func (w writer) inService(card *poll.Card) {
	if card.LinksRound.Ran {
		w.Flag(up, card.Up())
	}
}

// card is what the card says of itself.
func (w writer) card(card *poll.Card) {
	if !card.HBA.Known() {
		return
	}

	hba := card.HBA.Value
	w.Gauge(cardInfo, 1, hba.Model, hba.Firmware, hba.BIOS, hba.Driver, hba.DriverVersion, hba.SASAddress, card.Name, hba.Serial, hba.Assembly, hba.Chip, hba.NVData, hba.NVDataDefault, hba.MPI)
	if hba.Resets != nil {
		w.Total(cardResets, float64(pointer.From(hba.Resets)))
	}
	if hba.InFlight != nil {
		w.Gauge(cardInFlight, pointer.From(hba.InFlight))
	}
	if hba.Queue != nil {
		w.Gauge(cardQueue, pointer.From(hba.Queue))
	}
	for _, e := range hba.PCIeErrors {
		if w.First("pcie", e.Severity, e.Name) {
			w.Total(cardPCIeErrors, e.Count, e.Severity, e.Name)
		}
	}

	if hba.Slot == nil {
		return
	}

	// a speed or a width the kernel does not know is left off: 0 would say the link is down
	slot := pointer.From(hba.Slot)
	for d, value := range map[*prometheus.Desc]float64{cardSlotSpeed: slot.Speed, cardSlotMaxSpeed: slot.MaximumSpeed, cardSlotWidth: float64(slot.Width), cardSlotMaxWidth: float64(slot.MaximumWidth)} {
		if value > 0 {
			w.Gauge(d, value)
		}
	}
}

// links is the expanders, the phys and the devices that hang off the card.
func (w writer) links(card *poll.Card) {
	if !card.Links.Known() {
		return
	}

	links := card.Links.Value
	for _, e := range links.Expanders {
		if !w.skip.Has(skip.Expanders) && w.First(expanderLabel, e.Name) {
			w.Gauge(expanderInfo, 1, e.Name, e.Vendor, e.Product, e.Revision, e.SASAddress, e.ChipVendor, e.Chip, e.ChipRevision)
		}
	}

	for i := range links.Phys {
		if !w.skip.Has(skip.Phys) {
			w.phy(&links.Phys[i])
		}
	}

	for i := range links.Devices {
		if !w.skip.Has(skip.Devices) {
			w.device(&links.Devices[i])
		}
	}
}

// phy is one phy's link, and its error counts when it gave them. A phy with no link has a speed of 0, which is what it is running at.
func (w writer) phy(phy *poll.Phy) {
	number := strconv.Itoa(phy.Number)
	if !w.First(phyLabel, phy.Expander, number) {
		return
	}

	w.Gauge(phyInfo, 1, phy.Expander, number, string(phy.Attached))
	w.Gauge(phyLinkState, 1, phy.Expander, number, string(phy.Link))
	w.Gauge(phyRate, phy.Rate, phy.Expander, number)

	// a speed the phy does not say is left off: 0 would read as a phy that can do nothing
	for d, value := range map[*prometheus.Desc]float64{phyMaximum: phy.Maximum, phyMinimum: phy.Minimum, phyHWMaximum: phy.HardwareMaximum, phyHWMinimum: phy.HardwareMinimum} {
		if value > 0 {
			w.Gauge(d, value, phy.Expander, number)
		}
	}

	if phy.Errors == nil || w.skip.Has(skip.PhyErrors) {
		return
	}

	errors := pointer.From(phy.Errors)
	w.Total(phyErrors, float64(errors.InvalidDwords), phy.Expander, number, invalidDword)
	w.Total(phyErrors, float64(errors.RunningDisparity), phy.Expander, number, runningDisparity)
	w.Total(phyErrors, float64(errors.LossOfDwordSync), phy.Expander, number, lossOfDwordSync)
	w.Total(phyErrors, float64(errors.ResetProblems), phy.Expander, number, phyResetProblem)
}

// device is one device at the end of a line, under its serial number and the kernel's name for it.
func (w writer) device(device *poll.Device) {
	if !w.First(diskLabel, device.Serial, device.Disk) {
		return
	}

	// a device whose port has no phy the kernel lists has no phy to name
	phy := ""
	if device.Phy >= 0 {
		phy = strconv.Itoa(device.Phy)
	}

	w.Gauge(deviceInfo, 1, device.Serial, device.Disk, device.WWN, device.Vendor, device.Model, device.Revision, device.SASAddress, device.Address, device.Expander, phy, device.Enclosure, device.Slot, device.Protocol)
	if device.State != "" {
		w.Gauge(deviceState, 1, device.Serial, device.Disk, device.State)
	}
	if device.Sent != nil {
		w.Total(deviceSent, float64(pointer.From(device.Sent)), device.Serial, device.Disk)
	}
	if device.Completed != nil {
		w.Total(deviceCompleted, float64(pointer.From(device.Completed)), device.Serial, device.Disk)
	}
	if device.Errors != nil {
		w.Total(deviceErrors, float64(pointer.From(device.Errors)), device.Serial, device.Disk)
	}
	if device.Timeouts != nil {
		w.Total(deviceTimeouts, float64(pointer.From(device.Timeouts)), device.Serial, device.Disk)
	}
	if device.QueueDepth != nil {
		w.Gauge(deviceQueue, pointer.From(device.QueueDepth), device.Serial, device.Disk)
	}
	if device.Timeout != nil {
		w.Gauge(deviceTimeout, pointer.From(device.Timeout), device.Serial, device.Disk)
	}

	for d, value := range map[*prometheus.Desc]*uint64{deviceSize: device.Size, deviceRPM: device.RPM, deviceLogicalBlock: device.LogicalBlock, devicePhysicalBlock: device.PhysicalBlock} {
		if value != nil {
			w.Gauge(d, pointer.From(value), device.Serial, device.Disk)
		}
	}
	for d, on := range map[*prometheus.Desc]*bool{deviceWriteCache: device.WriteCache, deviceReadCache: device.ReadCache} {
		if on != nil {
			w.Flag(d, pointer.From(on), device.Serial, device.Disk)
		}
	}
}

// enclosures is each enclosure on the card and what it says of its slots.
func (w writer) enclosures(card *poll.Card) {
	if !card.Enclosures.Known() {
		return
	}

	for _, e := range card.Enclosures.Value {
		if !w.First(enclosureLabel, e.Name) {
			continue
		}

		w.Gauge(enclosureInfo, 1, e.Name, e.Vendor, e.Product, e.Revision, e.ID, e.Expander, e.VendorSpecific)
		if c := e.Commands; c != nil {
			for d, value := range map[*prometheus.Desc]*uint64{enclosureSent: c.Sent, enclosureCompleted: c.Completed, enclosureErrors: c.Errors, enclosureTimeouts: c.Timeouts} {
				if value != nil {
					w.Total(d, pointer.From(value), e.Name)
				}
			}
		}
		if w.skip.Has(skip.Slots) {
			continue
		}
		w.Gauge(enclosureSlots, float64(len(e.Slots)), e.Name)

		for _, slot := range e.Slots {
			if !w.First(slotLabel, e.Name, slot.Number) {
				continue
			}

			w.Gauge(slotStatus, 1, e.Name, slot.Number, slot.Status)
			w.Flag(slotFault, slot.Fault, e.Name, slot.Number)
			w.Flag(slotLocate, slot.Locate, e.Name, slot.Number)
			if slot.Powered != nil {
				w.Flag(slotPowered, pointer.From(slot.Powered), e.Name, slot.Number)
			}
		}
	}
}

// sensors is what the card and its enclosures measure of themselves and what its disks say of their power, where there was leave to ask.
func (w writer) sensors(card *poll.Card) {
	if !card.Sensors.Known() {
		return
	}

	sensors := card.Sensors.Value
	if !w.skip.Has(skip.CardSensors) {
		w.cardSensors(&sensors)
	}
	if !w.skip.Has(skip.EnclosureSensors) {
		w.enclosureSensors(&sensors)
	}

	for _, p := range sensors.Power {
		if !w.skip.Has(skip.DevicePower) && w.First("power", p.Serial, p.Disk) {
			w.Gauge(devicePower, 1, p.Serial, p.Disk, p.State, p.By)
		}
	}

	w.expanderEvents(&sensors)
	for i := range sensors.Disks {
		if w.First("disk sensors", sensors.Disks[i].Serial, sensors.Disks[i].Disk) {
			w.disk(&sensors.Disks[i])
		}
	}
}

// expanderEvents is what each expander says of itself when asked: what it counts on each phy, the faults it has recorded and the notices it has
// sent.
func (w writer) expanderEvents(sensors *poll.Sensors) {
	for _, e := range sensors.PhyEvents {
		number := strconv.Itoa(e.Phy)
		if !w.First("phy event", e.Expander, number, e.Name) {
			continue
		}

		switch e.Kind {
		case smp.PeakCount:
			w.Gauge(expanderPhyPeak, e.Value, e.Expander, number, e.Name)
		case smp.PeakSeconds:
			w.Gauge(expanderPhyPeakSeconds, e.Value, e.Expander, number, e.Name)
		default:
			w.Total(expanderPhyEvents, e.Value, e.Expander, number, e.Name)
		}
	}

	for _, f := range sensors.SelfConfig {
		if !w.First("faults", f.Expander) {
			continue
		}

		w.Gauge(expanderFaults, f.Recorded, f.Expander)
		if f.Latest != "" {
			w.Gauge(expanderLatestFault, 1, f.Expander, f.Latest)
		}
	}

	for _, b := range sensors.Broadcasts {
		phy := ""
		if b.Phy >= 0 {
			phy = strconv.Itoa(b.Phy)
		}

		reason := strconv.Itoa(b.Reason)
		if w.First("broadcasts", b.Expander, b.Kind, phy, reason) {
			w.Total(expanderBroadcasts, b.Count, b.Expander, b.Kind, phy, reason)
		}
	}
}

// disk is what one disk says of itself beyond its power state.
func (w writer) disk(d *poll.DiskSensors) {
	if d.Operation != "" {
		w.Gauge(deviceProgress, d.Done, d.Serial, d.Disk, d.Operation)
	}

	for _, c := range d.Conditions {
		for desc, on := range map[*prometheus.Desc]*bool{deviceConditionSupported: c.Supported, deviceConditionEnabled: c.Enabled} {
			if on != nil {
				w.Flag(desc, pointer.From(on), d.Serial, d.Disk, c.State)
			}
		}
		for desc, seconds := range map[*prometheus.Desc]*float64{deviceConditionTimer: c.Timer, deviceConditionRecovery: c.Recovery} {
			if seconds != nil {
				w.Gauge(desc, pointer.From(seconds), d.Serial, d.Disk, c.State)
			}
		}
	}
	for _, c := range d.Transitions {
		w.Total(devicePowerTransitions, c.Value, d.Serial, d.Disk, c.Name)
	}

	if c := d.Cycles; c != nil {
		for desc, value := range map[*prometheus.Desc]*uint64{deviceStartStop: c.StartStop, deviceLoadUnload: c.LoadUnload} {
			if value != nil {
				w.Total(desc, pointer.From(value), d.Serial, d.Disk)
			}
		}
		for desc, value := range map[*prometheus.Desc]*uint64{deviceStartStopLimit: c.StartStopLimit, deviceLoadUnloadLimit: c.LoadUnloadLimit} {
			if value != nil {
				w.Gauge(desc, pointer.From(value), d.Serial, d.Disk)
			}
		}
	}

	for _, e := range d.Errors {
		if e.Name == scsi.Bytes {
			w.Total(deviceBytes, e.Value, d.Serial, d.Disk, e.Operation)

			continue
		}

		w.Total(deviceOwnErrors, e.Value, d.Serial, d.Disk, e.Operation, e.Name)
	}
	if d.Defects != nil {
		w.Gauge(deviceDefects, pointer.From(d.Defects), d.Serial, d.Disk)
	}
	if d.Failing != nil {
		w.Flag(deviceFailing, pointer.From(d.Failing), d.Serial, d.Disk)
	}
	if d.Wear != nil {
		w.Gauge(deviceWear, pointer.From(d.Wear), d.Serial, d.Disk)
	}

	for _, l := range d.Links {
		port, phy := strconv.Itoa(l.Port), strconv.Itoa(l.Phy)
		w.Total(deviceLinkErrs, l.Errors.InvalidDwords, d.Serial, d.Disk, port, phy, invalidDword)
		w.Total(deviceLinkErrs, l.Errors.RunningDisparity, d.Serial, d.Disk, port, phy, runningDisparity)
		w.Total(deviceLinkErrs, l.Errors.LossOfDwordSync, d.Serial, d.Disk, port, phy, lossOfDwordSync)
		w.Total(deviceLinkErrs, l.Errors.ResetProblems, d.Serial, d.Disk, port, phy, phyResetProblem)
	}
}

// cardSensors is what the card measures and says of itself when asked: its temperature, speed and power, which connector each of its phys is
// wired to, and how often each link has changed.
func (w writer) cardSensors(sensors *poll.Sensors) {
	for _, t := range sensors.Temperatures {
		if w.First("temperature", t.Sensor) {
			w.Gauge(cardTemperature, t.Celsius, t.Sensor)
		}
	}
	if sensors.Speed > 0 {
		w.Gauge(cardSpeed, sensors.Speed)
	}
	if sensors.PowerMode != "" {
		w.States(cardPowerMode, mpt.PowerModes, sensors.PowerMode)
	}

	for _, r := range sensors.CardReadings {
		if number := strconv.Itoa(r.Sensor); w.First("card sensor", number) {
			w.Gauge(cardSensorTemperature, r.Celsius, number)
		}
	}
	if sensors.CardDevices != nil {
		w.Gauge(cardDevices, pointer.From(sensors.CardDevices))
		w.Gauge(cardRefusedDevices, len(sensors.Refused))
	}
	for _, d := range sensors.Refused {
		if phy := strconv.Itoa(d.Phy); w.First("refused", d.SASAddress) {
			w.Gauge(cardRefusedDevice, 1, d.SASAddress, d.Expander, phy, d.Reason)
		}
	}
	for _, l := range sensors.CardLimits {
		if sensor, limit := strconv.Itoa(l.Sensor), strconv.Itoa(l.Number); w.First("card limit", sensor, limit) {
			w.Gauge(cardSensorLimit, l.Celsius, sensor, limit)
		}
	}

	for _, c := range sensors.Connectors {
		number := strconv.Itoa(c.Phy)
		if !w.skip.Has(skip.Phys) && w.First("lane", "", number) {
			w.Gauge(phyConnector, 1, "", number, "", c.Connector)
		}
	}
	if w.skip.Has(skip.LinkChanges) {
		return
	}
	for _, c := range sensors.Changes {
		number := strconv.Itoa(c.Phy)
		if w.First("changes", c.Expander, number) {
			w.Total(phyChanges, c.Count, c.Expander, number)
		}
	}
	for _, c := range sensors.ExpanderChanges {
		if !w.skip.Has(skip.Expanders) && w.First("expander changes", c.Expander) {
			w.Total(expanderChanges, c.Count, c.Expander)
		}
	}
}

// enclosureSensors is what each enclosure measures and says of itself when asked, beside its slots.
func (w writer) enclosureSensors(sensors *poll.Sensors) {
	for i := range sensors.Enclosures {
		e := &sensors.Enclosures[i]
		if !w.First("sensors", e.Name) {
			continue
		}

		w.Flag(enclosureCondition, e.Conditions.Info, e.Name, conditionInfo)
		w.Flag(enclosureCondition, e.Conditions.NonCritical, e.Name, conditionNonCritical)
		w.Flag(enclosureCondition, e.Conditions.Critical, e.Name, conditionCritical)
		w.Flag(enclosureCondition, e.Conditions.Unrecoverable, e.Name, conditionUnrecoverable)

		for j := range e.Elements {
			w.element(e.Name, &e.Elements[j])
		}

		for _, lane := range e.Lanes {
			number := strconv.Itoa(lane.Phy)
			if !w.skip.Has(skip.Phys) && w.First("lane", lane.Expander, number) {
				w.Gauge(phyConnector, 1, lane.Expander, number, e.Name, lane.Connector)
			}
		}

		w.enclosureExtras(e)
	}
}

// enclosureExtras is what an enclosure says of its slots beyond their status and lights, and its pages of words on itself.
func (w writer) enclosureExtras(e *poll.EnclosureSensors) {
	for _, slot := range e.Marks {
		if !w.First("marks", e.Name, slot.Slot) {
			continue
		}

		for _, m := range slot.Marks {
			w.Flag(slotMark, m.Set, e.Name, slot.Slot, m.Name)
		}
	}

	for _, page := range e.Pages {
		w.Gauge(enclosurePage, 1, e.Name, fmt.Sprintf("%#02x", page))
	}
	for d, said := range map[*prometheus.Desc][]poll.Words{enclosureHelp: e.Help, enclosureString: e.Strings, enclosureNickname: e.Nicknames, enclosureFirmware: e.Firmware} {
		for _, words := range said {
			w.Gauge(d, 1, e.Name, strconv.Itoa(words.Subenclosure), words.Text)
		}
	}
}

// element is one thing in an enclosure that is not a slot: what the enclosure says of it, whether it has failed, and what it measures if it
// measures anything.
func (w writer) element(enclosure string, element *poll.Element) {
	if !w.First(elementLabel, enclosure, element.Kind, element.Name) {
		return
	}

	w.Gauge(elementStatus, 1, enclosure, element.Kind, element.Name, element.Status)
	w.Flag(elementFault, element.Fault, enclosure, element.Kind, element.Name)
	w.Flag(elementPredicted, element.PredictedFailure, enclosure, element.Kind, element.Name)
	if element.Locate != nil {
		w.Flag(elementLocate, pointer.From(element.Locate), enclosure, element.Kind, element.Name)
	}

	for d, value := range map[*prometheus.Desc]*float64{fanSpeed: element.RPM, temperature: element.Celsius, voltage: element.Volts, current: element.Amperes} {
		if value != nil {
			w.Gauge(d, pointer.From(value), enclosure, element.Name)
		}
	}

	for _, problem := range element.Problems {
		w.Flag(supplyProblem, problem.Set, enclosure, element.Name, problem.Name)
	}

	held := map[string]*prometheus.Desc{temperatureSensor: temperatureLimit, voltageSensor: voltageLimit, currentSensor: currentLimit}[element.Kind]
	if element.Limits == nil || held == nil {
		return
	}
	for limit, at := range map[string]*float64{limitHighCritical: element.Limits.HighCritical, limitHighWarning: element.Limits.HighWarning, limitLowWarning: element.Limits.LowWarning, limitLowCritical: element.Limits.LowCritical} {
		if at != nil {
			w.Gauge(held, pointer.From(at), enclosure, element.Name, limit)
		}
	}
}
