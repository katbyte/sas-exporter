# What needs root

Most readings come from the kernel's `/sys`. That needs no root, no privileged container and no maker's tool, and opens no device.

Three things are not kept there. They are asked of the hardware itself, through device files only root can open:

| What | Asked through |
|---|---|
| an enclosure's fans, power supplies, temperatures and voltages, and which connector each lane is wired to | the enclosure's own `/dev/sgN` |
| a card's own temperature, speed and power mode, the connectors its phys are wired to, and how often each link has changed | `/dev/mpt3ctl`, the `mpt3sas` driver's way in to its cards |
| the power state each SAS disk is in | the disk's own `/dev/sgN` |

Most [extras](readings.md#extras) are asked the same ways, and the expanders' through `/dev/bsg/expander-*`.

## Without root

- The program runs as it would anyway.
- The page lacks those readings.
- The log says why, once for each card.
- Nothing is counted as failed.

`--skip card-sensors` leaves the cards alone, `--skip enclosure-sensors` the enclosures and `--skip device-power` the disks, and the three together ask the hardware nothing. See [leaving parts out](readings.md#leaving-parts-out).

## What is asked

- All three only read.
- An enclosure's or a disk's device is opened for reading. The kernel then lets nothing through it but commands that read.
- A disk is asked how it is, which its electronics answer: a disk that is asleep stays asleep.
- A disk that takes seconds to fail to answer is not asked again until the program is restarted. The log says so.
- The question put to a card is the one its maker's own tools ask.
- Only questions that read can be sent: anything else is refused before a device is opened.
- Only cards on the `mpt3sas` driver are asked.
- An enclosure that will not give its limits, or which connector each lane is wired to, is not asked for that again.

## One caution about asking a card

- The driver gives a card ten seconds to answer each question.
- It resets a card that does not, which holds up every disk behind it while it comes back.
- A healthy card answers at once: in under a thousandth of a second on the cards this was written on.
- Each round asks a card about a hundred questions: one for each of its phys and each of its expanders' phys, answered from what the card already knows.
- The first question a card fails to answer is the last it is asked until the program is restarted. The log says so.
- `--skip card-sensors` leaves the cards alone altogether, and `--skip link-changes` only the hundred questions.

## One caution about asking an expander

- An expander is asked through its card, and the driver resets the card over one that does not answer, as above.
- The first expander that takes seconds to fail is the last asked that round, and is not asked again until the program is restarted.
- The expander extras are off unless turned on.

## Try it by hand first

```bash
sudo sas-exporter print --skip card-sensors    # the enclosures and the disks only
sudo sas-exporter print                        # the cards as well
```

The page then has the fans, the temperatures and each disk's power state on it. Anything that could not be asked is said in the log beside it.

## In a container

The default container is not root and is given no devices. For these readings it has to run as root and be given the machine's devices.

The simplest way gives it all of them:

```yaml
    user: root
    privileged: true
    volumes:
      - /dev:/host/dev:ro
    environment:
      SAS_EXPORTER_DEV: /host/dev
```

Or give it leave to read the two kinds of device it asks, and no others:

```yaml
    user: root
    device_cgroup_rules:
      - 'c 21:* r'    # /dev/sg*, which enclosures and disks are asked through
      - 'c 10:222 r'  # /dev/mpt3ctl, which cards are asked through
    volumes:
      - /dev:/host/dev:ro
    environment:
      SAS_EXPORTER_DEV: /host/dev
```

- The expander extras also need `cap_add: [SYS_RAWIO]`, and a rule for `/dev/bsg`: `ls -l /dev/bsg` shows its number. The kernel asks that of anything that speaks to an expander.
- The machine's `/dev` is mounted whole because an enclosure's `sgN` can be another number after a reboot.
- `ls -l /dev/sg0 /dev/mpt3ctl` shows the numbers a rule is written with.
- [`docker-compose.yml`](../docker-compose.yml) has these lines commented out.

## Everything else in a container

- Nothing is mounted and no privilege is given.
- Docker gives every container a read-only `/sys` of its own, and the machine's SAS cards are in it.
- `--sysfs` says where `/sys` is, for a container given the host's somewhere else.
- The example publishes the port on `127.0.0.1` only, since the page needs no password. Drop the address when it is scraped from another machine.
