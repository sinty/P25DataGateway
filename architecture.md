# P25 conventional packet data

## What the change adds

The [MMDVMHost proposal](https://github.com/sinty/MMDVM-Host/compare/0b8f573...d4563c5) adds an optional data path to a duplex P25 Phase 1 conventional hotspot. The [companion gateway](https://github.com/sinty/P25DataGateway) runs as a separate process on the same machine.

| Capability | MMDVMHost change | P25DataGateway service |
| --- | --- | --- |
| Receive packet data | Decode packets across modem frames, validate headers, block numbers and checksums | Receive validated IPv4 datagrams |
| Register a radio | Answer authorised connection requests, assign an address and maintain the radio link | Match the numeric ID to a local callsign and verify application readiness |
| Recover damaged packets | Request or repeat selected blocks in either direction | Receive the complete datagram after repair |
| Exchange texts | Schedule radio transmissions and report link acknowledgements | Handle Motorola ARS and TMS, echo, local routing, offline queue and delivery receipts |
| Resume service | Report active leases and check eligible recovery candidates | Save verified leases and recheck the radio after a restart |
| Request a location | Admit the immediate request and its response | Require explicit permission, match one reply and expire the result |
| Connect other software | Provide one local P25D client | Offer an HTTP API, an optional browser panel, MQTT events and optional APRS-IS messaging |

**Default behaviour.** An empty `FNEIds` list disables packet replies. The external data connection is disabled by default. Existing voice installations can run without the Go service, SQLite or a browser. The fork also has optional built-in test responders. Selecting the external gateway replaces those responders.

[Explore a packet](https://sinty.github.io/P25DataGateway/) · [Set up a radio](radio-setup.md) · [Install the gateway](https://github.com/sinty/P25DataGateway#readme)

## Where each part runs

```mermaid
flowchart TB
    R["Subscriber radio<br/>P25 conventional, ARS, TMS"]
    M["Duplex MMDVM HAT<br/>RF modem"]
    R <-->|"C4FM over the air"| M
    subgraph computer["Hotspot computer"]
        H["MMDVMHost<br/>CAI, registration, retries"]
        G["P25DataGateway<br/>ARS, TMS, LRRP, queue"]
        V["P25Gateway<br/>voice"]
        D[("SQLite")]
        H <-->|"P25D v1 · loopback TCP 42030"| G
        H <-->|"P25 Network"| V
        G <--> D
    end
    M <-->|"Serial modem frames"| H
    subgraph clients["Operators and external systems"]
        B["Browser"]
        A["Local applications"]
        Q["MQTT broker"]
        P["APRS-IS"]
    end
    B <-->|"Separate web panel"| G
    A <-->|"Local HTTP API"| G
    G -->|"Events"| Q
    G <-->|"Optional public messages"| P
```

The HAT modulates and demodulates the RF signal. MMDVMHost owns the modem, channel arbitration and time-sensitive replies. The gateway can queue a message while the radio is away. It cannot key the modem directly. Voice uses the existing `[P25 Network]` path to P25Gateway and shares airtime with packet traffic.

**Pi-Star OS.** At the time of development the gateway interface is separate from the Pi-Star OS dashboard (MCP). The gateway embeds its own English/Russian web server, with a separate address, sign-in and settings. The panel is optional and disabled by default. The [public preview](https://github.com/sinty/P25DataGateway/blob/main/docs/overview-en.png) uses simulated stations. The packet explorer is a static teaching aid with no access to the panel.

## Protocols and boundaries

| Layer | What crosses the boundary |
| --- | --- |
| P25 Common Air Interface (CAI) | Phase 1 FDMA. The network identifier carries the network access code (NAC) and data unit identifier (DUID). A packet data unit (PDU) carries a coded header and zero or more coded blocks. |
| Conventional data registration | The radio and fixed network equipment (FNE) exchange CONNECT, ACCEPT, acknowledgements and DISCONNECT. Service access point (SAP) `0x20` selects registration. The 24-bit logical link ID (LLID) identifies a radio. |
| Packet transport | SAP `0x04` carries IPv4. The project accepts a bounded subset of UDP traffic. Confirmed data uses link responses, a three-bit sequence number N(S) and selective retry. |
| Motorola applications | Automatic Registration Service (ARS) on UDP 4005, Text Messaging Service (TMS) on UDP 4007 and optional Location Request and Response Protocol (LRRP) on UDP 4001. These ports are inside radio packets. No LAN UDP listeners are required. |
| Local process interface | P25D v1 is specific to this project. The host connects to the gateway on `127.0.0.1:42030`. P25D never goes over the air. |
| Management and integrations | Local HTTP with a bearer token, a separate browser interface, optional MQTT event publication and optional APRS-IS messaging. These protocols terminate at the gateway. |

For the standards context see the [Project 25 catalogue](https://www.project25.org/images/stories/ptig/P25_Standards_Documents/P25%20SC%2024-09-002%20P25%20TIA%20Standards_Approved%20Sep2024.pdf#page=2), particularly TIA-102.BAAA (FDMA air interface), BAEB (IP data bearer) and BAEJ (conventional management). The descriptions here document the implemented subset. Motorola payload formats, P25D, lease timers and queue policy have separate interoperability requirements. This project makes no conformance claim.

### How a packet survives a damaged block

1. The host strips modem metadata and skips two status bits after every 70 information bits. A full modem chunk holds 216 bytes. Only the first chunk starts with sync and NID. A block can cross a chunk boundary.
2. Each coded block occupies **196 bits**. Rate 1/2 decoding gives a 12-byte header with CRC-16, or 12 bytes of unconfirmed data. Rate 3/4 decoding gives an 18-byte confirmed block with a seven-bit serial, CRC-9 and 16 bytes of data.
3. For eligible confirmed IP packets, the receiver can send a class 2, type 0 response. Each zero in its 64-bit bitmap requests an original serial, starting with the low bit of byte zero. For example, `FA FF FF FF FF FF FF FF` requests blocks 0 and 2. Unused bits stay set.
4. The sender repeats just those blocks with the full-message flag clear, keeping the original serials and sequence. Each peer can have one repair in progress per direction, up to 32 blocks and two requests within the original deadline. The receiver checks the reassembled packet CRC-32 including padding before removing the padding and handing up the payload.

A long downlink text can span several modem writes as **one** confirmed PDU. This is separate from splitting a datagram into multiple P25 fragments. The gateway limits text to 200 UTF-16 code units.

## From channel selection to a delivered text

The HAT is implicit in each radio arrow below. The diagram shows the usual order for a new registration and a subsequent downlink.

```mermaid
sequenceDiagram
    participant R as Radio
    participant H as MMDVMHost
    participant G as P25DataGateway
    participant A as Local client
    R->>H: CONNECT (LLID, requested IP)
    H-->>R: Link ACK for CONNECT
    H->>R: ACCEPT (assigned IP)
    R-->>H: Matching link ACK for ACCEPT
    H->>G: UP with remaining lease
    R->>H: ARS device registration (4005)
    H->>G: IP if changed, then RX
    G->>H: TX with ARS response
    H->>R: ARS response
    R-->>H: Link ACK
    H-->>G: STATUS ACK
    G->>H: TX with TMS availability probe
    H->>R: Service probe (4007)
    R-->>H: Link ACK and separate TMS response
    H-->>G: STATUS ACK and RX with service response
    A->>G: POST messages
    G-->>A: HTTP 202 queued
    G->>H: TX with text
    H->>R: Confirmed IP PDU
    R-->>H: Link ACK
    H-->>G: STATUS ACK (air_ack)
    R-->>H: TMS receipt with message ID
    H-->>G: RX (delivered)
    A->>G: GET messages by ID
    G-->>A: delivered
```

The ARS device ID must match the LLID. A link timeout on the ARS reply allows one retry after 1.1 seconds. After its ACK the gateway schedules a TMS probe after 2.8 seconds. The four-byte service reply establishes readiness. A five-byte message receipt carries a separate five-bit TMS ID.

| Evidence | What it establishes |
| --- | --- |
| `queued` or HTTP 202 | The gateway accepted work. The radio may be offline. |
| `sending` | The gateway started a transmission attempt. |
| `air_ack` | The radio acknowledged the link packet. A receipt can still time out as `unconfirmed`. |
| `delivered` | The gateway received a matching application receipt. Human reading is unknown. |
| `uncertain` | An in-flight result was lost. Automatic replay could duplicate a text. |
| APRS `ack` or `rej` | A separate APRS transaction matched its sender, destination and message number. |

A TMS receipt can arrive first. The gateway records delivery and sends `FINISH` for the matching outstanding request. The host releases that request without inventing a link ACK. A late status cannot undo delivery.

## Identity, addresses and recovery

- **Node** identifies the host. **LLID** identifies the subscriber. **Callsign and SSID** address an APRS endpoint. The same number may appear as Node and LLID in a single-radio example. Service ID `2` is reserved.
- The host assigns consecutive reservations in `FNEIds` order. The gateway shows `reservedIP` even offline, `ip` for the logical lease and `rfIP` for the radio address. Strict mode requires the reserved address. With Motorola compatibility, a zero-address CONNECT followed by a validated ARS request can select that LLID's automatic address on RF. The host rewrites IP and UDP checksums and keeps the reserved address on P25D. `10.0.0.2` is the in-packet service address.
- A matching ACK for ACCEPT starts a one-hour lease. The gateway stores a TMS-ready registration with its absolute expiry. A normal TCP reconnect gets the host's current list. Only a new host's first snapshot opens a recovery window for saved, unexpired, matching candidates. Recovery permits a service check while ordinary traffic is blocked. DISCONNECT and expiry invalidate the registration.
- With 55 seconds or less left and no outstanding work, the gateway schedules a check with a 16-second response window and at most two probe attempts. Only a valid service response in the final minute can extend the lease by an hour. Reconnection, ARS and link ACKs alone leave the deadline unchanged. A missing response can leave the radio offline until a new CONNECT.

## P25D v1 for implementers

All integers are big-endian. The first four bytes count the bytes **after** the length field (24–1048). Offsets below start at the length field.

| Bytes | Field |
| --- | --- |
| 0–3 | Length |
| 4–7 | ASCII `P25D` |
| 8–11 | Version 1, operation, flags, reserved zero |
| 12–27 | Four uint32 values for ID, session, request and IPv4 |
| 28 onward | Operation-specific payload, up to 1024 bytes |

| Operation | Direction and meaning |
| --- | --- |
| 1 HELLO, 14 IP_POOL, 11 SNAPSHOT | Host → gateway. Identify Node, optionally publish inclusive pool bounds in IP and request plus ordered uint32 LLIDs, then end the active list after any UP frames. Pool flag 1 permits Motorola aliases. SNAPSHOT flag 1 marks a new host. |
| 2 UP, 3 IP, 4 DOWN | Host → gateway. UP carries milliseconds left and state 0 (CAI), 1 (ARS) or 3 (checking). IP precedes RX on address change. DOWN closes the session. |
| 5 RX, 6 TX | RX goes to the gateway, TX to the host. Payload is a complete IPv4 datagram. The host checks the session, address, UDP service and radio availability before transmission. |
| 7 STATUS | Host → gateway. Flags 1–6 mean queued, ACK, NACK, busy, invalid and timeout. Match ID, session, request and IP. |
| 8 PING, 9 PONG, 10 POSITION | Gateway heartbeat, host reply and separate host report of embedded voice position data. |
| 12 RESTORE, 13 FINISH | Gateway → host. Propose a saved lease for verification, or close the exact pending request on an early application receipt. |

Flag `0x04` on UP, IP and RESTORE selects the RF alias. The transport trusts local processes and has no authentication of its own. Keep it on loopback. Restrict access to SQLite, which can contain plaintext messages and voice positions. LRRP results stay in memory. APRS-IS is public. Neither an LLID nor a callsign authenticates a person.

## Review and test scope

| Review area | Implementation and evidence |
| --- | --- |
| Modem boundaries and integrity | [P25Control.cpp](https://github.com/sinty/MMDVM-Host/blob/data/p25/P25Control.cpp), [P25PDU.cpp](https://github.com/sinty/MMDVM-Host/blob/data/p25/P25PDU.cpp), [P25Trellis.cpp](https://github.com/sinty/MMDVM-Host/blob/data/p25/P25Trellis.cpp) and [synthetic test vectors](https://github.com/sinty/MMDVM-Host/blob/data/p25/tests/README.md) |
| Registration and transport | [P25FNE.cpp](https://github.com/sinty/MMDVM-Host/blob/data/p25/P25FNE.cpp), [P25DataNetwork.cpp](https://github.com/sinty/MMDVM-Host/blob/data/p25/P25DataNetwork.cpp) and [wire.go](https://github.com/sinty/P25DataGateway/blob/main/wire.go) |
| Recovery and applications | [radio.go](https://github.com/sinty/P25DataGateway/blob/main/radio.go), [recovery tests](https://github.com/sinty/P25DataGateway/blob/main/recovery_test.go), [pool tests](https://github.com/sinty/P25DataGateway/blob/main/pool_test.go) and [location tests](https://github.com/sinty/P25DataGateway/blob/main/location_test.go) |

Run `make -j3 all test-p25-pdu` in the Linux host checkout. In the gateway checkout run `go test -count=1 -timeout 45s ./...` and `go vet ./...`. These checks use synthetic data and local sockets.

RF trials used **one APX 6000** and a Pi-Star build with additional local controls. Registration, TMS, selective retry in both directions, recovery and delivery after restart were observed. One renewal failed without a service response. The cause remains open. LRRP returned `0x200` (insufficient accuracy), so a valid over-the-air fix remains unverified. Multi-radio routing and APRS receipts used isolated fixtures. Public APRS transmission was outside those tests.

The current scope is one host, up to 32 permitted IDs and clear conventional data. Trunking, Phase 2, general IP forwarding, automatic location polling and routing between hotspots are outside this implementation.
