# P25DataGateway

P25DataGateway is an experimental Go service for one duplex P25 Phase 1 conventional hotspot and up to 32 authorised radio IDs. It lets radios exchange data without pressing the push-to-talk button.

- Use the [MMDVMHost data/p25 branch](https://github.com/sinty/MMDVM-Host/tree/data/p25) for radio registration and selective retransmission of missing blocks. The gateway checks Automatic Registration Service (ARS) and Text Messaging Service (TMS) readiness.
- Exchange texts, route messages locally and queue offline delivery in SQLite. Track radio acknowledgements and TMS receipts separately.
- Recover eligible sessions after a restart. Inspect status through the HTTP API, MQTT events or the optional browser panel.
- Optionally bridge messages to APRS-IS or request one-time or periodic LRRP reports from an authorised radio.

**[Architecture and sequence diagrams][architecture] · [Proposed MQTT services](#proposed-mqtt-services) · [Interactive P25 packet explorer](https://sinty.github.io/P25DataGateway/) · [APX radio setup and troubleshooting][radio-setup]**

P25Gateway continues to carry voice. P25DataGateway accepts one host connection over the P25D v1 protocol. It does not route traffic between hotspots or provide general IP access to the LAN. The embedded management panel runs separately from the Pi-Star OS dashboard.

RF tests with one APX 6000 confirmed registration, TMS delivery, recovery after a restart and selective block retransmission in both directions. Tests of multi-radio routing and APRS acknowledgements used local simulators. The screenshot below shows simulated radios.

![P25DataGateway overview with two simulated radios](docs/overview-en.png)

## Getting started

1. Install Go 1.22.1 or later. Run `go test -timeout 45s ./...`, `go vet ./...` and `go build -o bin/P25DataGateway .`. Tests use temporary data and local sockets.
2. Copy [gateway.example.json](gateway.example.json) to a private `gateway.json`. Set `Node` to the host's P25 ID and `Database` to a writable SQLite path. Set `Directory` to a trusted local Radio ID export with numeric ID and callsign separated by whitespace, comma or semicolon. Keep it current. Registration performs no online lookup.
3. Set `Radios` to a map of permitted LLIDs to APRS SSIDs (0–15). SSID 0 leaves a callsign unchanged and 7 turns N0CALL into N0CALL-7. The numeric ID is the registration key. ID 2 belongs to the service. Replace the sample ID 1000001 on both sides.
4. Follow the [host and radio checklist][radio-setup]. Set `Duplex=1` and `RemoteGateway=0` on the host. Configure a local `[DMR Id Lookup]` file and list the permitted radio IDs in `FNEIds`. For the first test, leave APRS-IS, location requests and the panel disabled.
5. Set a random `P25_API_TOKEN` of at least 24 characters or disable the API with `HTTP=0`. Start the gateway before MMDVMHost. Keep credentials, SQLite, the directory file and backups private. The database holds plaintext texts and can hold voice positions. Limit access to local sockets and the broker.

Run from the checkout after editing the configuration. The examples create a temporary API token for the current shell. Use a securely stored token for a persistent service.

**Windows PowerShell**

```powershell
if (-not (Test-Path gateway.json)) { Copy-Item gateway.example.json gateway.json }
.\run.ps1 -Test
$env:P25_API_TOKEN = [guid]::NewGuid().ToString("N")
.\run.ps1 -Config gateway.json
```

**macOS or Linux**

```sh
test -e gateway.json || cp gateway.example.json gateway.json
sh run.sh --test
export P25_API_TOKEN="$(openssl rand -hex 24)"
sh run.sh gateway.json
```

## Host addressing

Add these settings to the corresponding sections of the MMDVMHost INI file. The host connects to the gateway on `127.0.0.1:42030` over TCP. Enabling the external gateway replaces the host's built-in application handlers. The host still applies `SelfOnly` and its whitelist. If Pi-Star generates the INI file, check these settings again after saving a profile.

```ini
[P25]
FNEIds=1000001
FNEIPPool=10.25.0.10-10.25.0.41
FNEIPMotorola=1

[P25 Data Network]
Enable=1
GatewayPort=42030
```

MMDVMHost defines the address pool and sends it to the gateway each time it connects. The first ID in `FNEIds` reserves `10.25.0.10`. A second ID would reserve `10.25.0.11`. Reservations persist while radios are offline. Use the registration status to check whether a radio is connected.

The order of keys in `Radios` has no effect on addresses. Append new IDs to `FNEIds` to preserve existing reservations. Reordering or deleting entries can shift addresses, invalidate saved registrations and require changes to static radio profiles.

| Host option | Effect |
| --- | --- |
| `FNEIPPool` | Inclusive range within one private /24, host octets 1–254. Exclude 10.0.0.2 and allow one slot per ID. An invalid range disables registration. |
| `FNEIPMotorola=0` | Strict mode. Each radio must use its reservation. |
| `FNEIPMotorola=1` | Permit the same ID's verified automatic address on RF after a zero-address CONNECT and valid ARS. The gateway still uses the reservation. |

Omit both pool options for legacy addressing. No LAN route is created. A zero-address CONNECT gets the reserved address in ACCEPT when pooling is enabled. The radio must acknowledge ACCEPT before the lease becomes active. For upgrades from version 04, stop the service and back up SQLite including any WAL before the first start. The gateway adds an alias field to saved registrations. Update both components for pool support.

### Managed radio list

An installation with a matching host integration can replace `Radios` with `"RadiosFile": "/etc/p25-lab/radios.conf"`. Only the separate Pi-Star test build reads this file directly on the host. The public fork uses `FNEIds`. The first record must be the active Node. Use up to 32 unique lines of `ID SSID`, one space, decimal numbers without leading zeros and an LF after each line. A dash in place of SSID disables a radio while preserving its slot. IP_POOL must match the full order, including disabled slots.

Validate with `P25DataGateway -radios-file radios.conf -directory DMRIds.dat -node 1000001 list`. Replace `list` with `add ID SSID`, `remove ID` or `ssid ID SSID` to print a revised list. Write to a separate file and check success before stopping both services and replacing the file atomically. Start the gateway first. Preserve existing mappings on first migration. Later revocations or callsign/SSID changes clear affected subscriptions, positions and leases and put pending messages involving the radio on hold (`held`).

## Alpine Linux with OpenRC

[deploy/openrc](deploy/openrc) provides a service and launcher. For a first installation, build the binary for the target architecture and run these commands as an administrator from the project directory.

```sh
install -d -o root -g root -m 0755 /usr/local/lib/p25datagateway
install -o root -g root -m 0755 bin/P25DataGateway /usr/local/bin/P25DataGateway
install -o root -g root -m 0755 deploy/openrc/launch /usr/local/lib/p25datagateway/launch
install -o root -g root -m 0755 deploy/openrc/p25datagateway /etc/init.d/p25datagateway
```

The default service account is an existing unprivileged `p25data` user with working directory `/var/lib/p25datagateway`. Override `gateway_user` and `gateway_dir` in root-owned `/etc/conf.d/p25datagateway`. Give the service user a private directory (0700) containing `gateway.json`, a single-line `api-token` file and any existing database (0600). Check directory lookup access and the configured database path. Stop old processes and back up the database and WAL before migration. Never run two instances against one database.

```sh
rc-update add p25datagateway default
rc-service p25datagateway start
rc-service p25datagateway status
```

The service starts before pistar-mcp or mmdvmhost. The launcher reads the secret after switching users. `supervise-daemon` supervises the process and logs go to syslog. Installation leaves the host and RF reply policy unchanged. Recovery requires correct clocks, an unexpired lease and a reachable radio during the initial host snapshot. To stop the service use `rc-service p25datagateway stop`. To disable autostart use `rc-update del p25datagateway default`.

## Embedded panel

The binary includes the panel's HTML, CSS and JavaScript. An empty `WebListen` disables the panel. The local API uses its own token on loopback.

Select **EN** at sign-in or in the navigation menu to use the panel in English. The browser remembers your choice. Opening `/?lang=en` or `/?lang=ru` overrides that choice. With no saved selection or URL override, the panel uses Russian for browsers whose primary language is Russian and English otherwise. Switching languages preserves drafts, unsaved settings and message text.

1. As the service user, run `P25DataGateway -init-web 192.168.1.25` in the private working directory, substituting the device's private LAN IPv4. This creates a separate `web-access` sign-in key, `web-tls.key` and a one-year self-signed `web-tls.crt` without overwriting existing files.
2. Set `"WebListen": "192.168.1.25:8443"` and restart. Choose a free port from 1024 through 65535. Keep the panel off the public internet.
3. Open `https://192.168.1.25:8443/` and verify the SHA-256 certificate fingerprint against the initialisation output through a trusted channel before entering the sign-in key. An administrator can read history and send TMS. To rotate keys, secure all three files in a private archive outside the working directory, initialise again and restart.

For loopback or SSH use `-init-web 127.0.0.1` and `"WebListen": "127.0.0.1:8086"`. This creates just the sign-in key. An example tunnel is `ssh -N -L 127.0.0.1:8086:127.0.0.1:8086 user@host`. Open `http://127.0.0.1:8086/` using the exact configured host and port.

The panel shows registration, addresses, ARS, TMS, queues, subscriptions, authorised LRRP requests and the last 100 events. Echo, routing, welcome text, queue lifetime and blocks on APRS transmission or location requests take effect immediately. Shortening the lifetime can expire pending messages. Overrides persist per Node in SQLite `web_preferences` even after disabling the panel. Restore file defaults in Settings. The panel cannot grant extra system permissions or change the roster, pool or credentials.

## Registration and messaging

The gateway reports three stages separately.

1. **P25 Common Air Interface (CAI)** — The host activates the lease when the radio acknowledges `ACCEPT`.
2. **ARS (UDP 4005)** — The radio registers with the service. If the radio fails to acknowledge the ARS reply, the gateway schedules one retry after 1.1 seconds (`ars_retry`). A new registration request replaces the pending reply. A second timeout produces `ars_timeout`.
3. **TMS (UDP 4007)** — After the ARS acknowledgement, the gateway sends a service check. A reply from the TMS application confirms readiness.

### TMS commands

Send a new TMS message to **2**. `ID` and `STATUS` report identity and APRS status. `HELP` lists commands. `ECHO text` returns the text. With `Echo=true` other text to 2 is echoed in full, including any quotation added by the radio. With `Route=true` the gateway queues messages for another permitted radio. Direct peer IP addressing requires a known destination session at the host. The limit is 200 UTF-16 code units.

### Local HTTP API

The default API base is `http://127.0.0.1:8085/api/v1/`. Send `Authorization: Bearer <token>` with each request.

| Request | Result |
| --- | --- |
| `GET health` | Host link, Node, aprsOnline, aprsVerified, aprsMode and optional ipPool |
| `GET radios` or `GET radios/1000001` | Reservation (reservedIP), logical lease (ip), radio address (rfIP), registration, recovery, ARS, TMS and subscriptions |
| `POST messages` | Example body `{"destination":1000001,"text":"TEST"}`. HTTP 202 means queued. |
| `GET messages` or `GET messages/1` | Up to 100 recent records or one by number |
| `POST` or `GET radios/1000001/location` | Request one report with an empty POST or read its latest status |
| `GET positions` | Latest positions from P25 voice frames |
| `GET radios/1000001/statuses` | Up to 100 conventional status receptions, newest first |
| `POST radios/1000001/status-query` | Submit one conventional status query with an empty body. HTTP 202 means the gateway submitted it to the host. |
| `GET radios/1000001/status-query` | Read support, request time, state, cooldown and any returned code. This never transmits. |
| `GET status-labels` | Display names keyed by decimal status code, shared by radios on this node |
| `PUT status-labels` | Set a name with `{"Code":1,"Label":"Available","Previous":""}`. Supply the current name in `Previous` when editing. An empty `Label` removes the name. |
| `PUT` or `DELETE radios/1000001/subscriptions/SELF` | Enable or disable personal delivery without a body. Replace SELF with a configured group for group subscriptions. |

### Conventional radio status

Use a host with P25D operation 15 and set `FNEStatusTarget` under `[P25]` to the decimal dispatch address programmed in the radio. Keep the sender in the host and gateway access lists. Reception works without an IP registration. The host can acknowledge a status while the gateway is disconnected. Events missed during a disconnect are not replayed.

The **Radios** page shows the latest report and its history. Each record includes `Time` (Unix milliseconds at reception), `Code` (user status), `Unit` (unit status), `Target` (dispatch address), `ACKQueued` and the current `Label`. A queued ACK only describes the host queue. The radio display confirms reception. Adjacent identical reports up to eight seconds apart are grouped for display. **All frames** shows each reception, including possible repeat presses.

Codes range from 0 to 255. Names are limited to 14 characters and apply to the entire history. Editing a name leaves the radio configuration unchanged. HTTP 409 means another editor changed that name. Reload the names before saving again.

### Requesting a status

On **Radios**, select the destination in **Status history**, choose **Request status** and confirm. The host must advertise P25D operation 16 after its snapshot. The radio must be configured to answer status requests on its conventional system. No IP registration is required. There is one attempt per confirmation, with a 16-second interval across the node. HTTP 409 indicates an unavailable host or conflicting radio activity, and 429 indicates the cooldown.

The latest query starts in `submitted`. A host queue entry changes it to `queued`. Only a matching Status Query Response can produce `answered` and a `Code`, including zero. The host accepts a reply for eight seconds and the gateway allows ten seconds including communication overhead. Other outcomes are `busy`, `rejected`, `timeout`, `disconnected` and `storage_error`. A timeout leaves the last known status intact. No automatic retry occurs.

In the history, `Queried=true` identifies a reply. This frame requires no status update ACK. A manual Status Update received during the wait is stored separately and does not complete the query.

### Delivery status

| Status | Meaning |
| --- | --- |
| `queued` | The message is waiting for transmission. The default queue lifetime is 24 hours. |
| `sending` | Transmission has started. |
| `air_ack` | The radio has acknowledged the packet over the air. |
| `delivered` | The gateway has received a TMS delivery receipt. It cannot tell whether anyone has read the message. |
| `uncertain` | Transmission started but its outcome is unknown. The gateway never automatically replays it. |
| `unconfirmed` | The TMS receipt window elapsed. The radio may have received the message. |
| `failed` | The host rejected the request or the radio rejected the retry. |
| `expired` | The queued message reached the configured lifetime without being sent. |

After two minutes without a verified TMS response or valid incoming TMS traffic, the gateway checks the radio before taking a text out of the queue. A link ACK alone cannot release the text. After two unanswered probes the gateway waits a minute before another mail check. The original queue lifetime still applies.

A matching radio NACK allows one retry after checking availability. SQLite keeps the same message row and TMS sequence in `retry_seq`. A matching receipt while the retry is queued cancels that retry. A missing link ACK starts a 20-second wait for a TMS receipt. An ambiguous timeout never triggers an automatic resend. A busy host can defer a packet before any transmission.

On startup, a stored expiry more than one hour in the future indicates a clock inconsistency. The gateway waits up to 120 seconds for the clock to catch up before listening for the first host snapshot. If the clock is still inconsistent, it skips saved registrations. A valid restore always requires a fresh TMS response.

## MQTT today

The optional `MQTT` setting enables one-way telemetry. The gateway publishes events to `p25data/events` without message text or location coordinates. Events use QoS 0 and can be missed during a disconnect. Use the local HTTP API to check [delivery status](#delivery-status). The gateway currently accepts no commands over MQTT.

## Proposed MQTT services

**This interface is not implemented yet.** A radio operator could send `WX MINSK` to a weather contact and receive the forecast as a normal TMS reply. A developer could add or update that service without rebuilding MMDVMHost or P25DataGateway.

On Pi-Star OS, the proposed default is to reuse the existing Mosquitto broker at `127.0.0.1:1883` for both telemetry and local services. This requires no changes to the system broker.

```mermaid
flowchart TB
    R["P25 radio"] <-->|"RF"| H["MMDVMHost"]
    H <-->|"P25D v1"| G["P25DataGateway"]
    H -->|"Host events and APRS data"| B["Pi-Star Mosquitto<br/>127.0.0.1:1883"]
    G <-->|"Events and TMS service traffic"| B
    B --> M["Pi-Star MCP"]
    B --> A["APRSGateway"]
    B <--> W["Weather"]
    B <--> D["DX alerts"]
    B <--> S["Satellite passes"]
```

MMDVMHost would continue to handle the radio link. P25DataGateway would keep telemetry on `p25data/events`. Only texts addressed to a configured service would enter MQTT. Under `p25data/services/weather/`, the gateway would publish commands to `rx`, accept replies on `tx` and report delivery on `status`. It would validate every send request and manage the radio queue.

Each service would interpret its own commands and store its own subscriptions and schedules. Local radio-to-radio messaging and the gateway's built-in APRS commands on ID 2 would remain independent of MQTT.

**Trust boundary.** Sharing an anonymous local broker assumes all local clients are trusted. Topic names alone cannot restrict access. The service broker address and topic prefix would be configurable so operators could choose a separate broker with authentication and per-topic permissions when isolation is needed.

## APRS-IS

APRS is disabled in the example. Tests use a local simulator. With `APRS.Enable` the gateway uses one LoginID and a [g/ message filter](https://www.aprs-is.net/javAPRSFilter.aspx) for radio and group addresses. Subscriptions persist in SQLite. Personal delivery matches the exact callsign and SSID.

Use TMS Compose to send commands to 2. To reply, compose a fresh command addressed to the original sender. Multiline commands with quotations are rejected.

| Command | Action |
| --- | --- |
| `APRS STATUS` | Show the address, personal subscription and mode (DISABLED, OFFLINE, RX ONLY or RX/TX). |
| `APRS ON`, `APRS OFF` | Change personal reception and sending eligibility. Group subscriptions are separate. |
| `APRS N0CCC-9 Hello` | Queue a message for N0CCC-9. `APRS QUEUED` confirms queue admission. A separate `ack` or `rej` reports the recipient's response, if available. |
| `SUB BLN0TEST`, `UNSUB BLN0TEST`, `LIST` | Manage configured Groups. SELF is reserved for personal delivery. |

### Multiple callsigns on one hotspot

For `LoginID=1000001` and `Radios={"1000001":7,"1000002":8}` with N0AAA and N0BBB in the directory, the login is N0AAA-7. The second radio sends as N0BBB-8. Replies to N0BBB-8 go to 1000002. Assign different SSIDs to devices sharing a callsign. Enabled APRS requires unique addresses. Use only authorised identities. Radio IDs provide no proof of identity.

The gateway matches receipts by sender, recipient and message number. When transmission is permitted it acknowledges numbered incoming messages on queue admission. TMS delivery is separate. Duplicates within 30 minutes get another acknowledgement without another queue entry. Each radio can have ten pending inbound APRS messages. If an `ack` or `rej` arrives before the gateway sends the `APRS QUEUED` notice for the same destination and number, the gateway marks the notice as `superseded`.

### Connecting to APRS-IS

APRS-IS texts are public. This gateway sends no coordinates to APRS-IS.

On Pi-Star with OpenRC, an existing profile can be selected with `export P25_APRS_INI=/etc/aprsclients/APRSGateway.ini` in `/etc/conf.d/p25datagateway`. Grant the service read access. Startup checks the LoginID base callsign and server endpoint against the profile. Restart after changes. Keep passcodes out of JSON, logs and Git. For reception only set `Enable=true` and `Transmit=false`. Plain TCP offers no confidentiality.

Outbound messaging requires a personal subscription, `APRS.Transmit`, `APRS_IS_PASSCODE` and a [verified login](https://www.aprs-is.net/Connecting.aspx). The gateway limits each ID to four messages per minute and 1–67 printable ASCII characters excluding `|`, `~` and `{`. See [APRS101](https://www.aprs.org/doc/APRS101.PDF#page=81). Public transmission was outside the test scope.

## Optional PAN counter test

Disabled by default. A compatible host can accept a synthetic sample from one external terminal behind a registered radio. For a synthetic example, set `FNETerminal=1000001@172.20.56.23` in the host P25 section and add `"Terminal": {"1000001":"N0AAA-7"}` at the gateway configuration root. Use the actual DHCP client address and authorised callsign-SSID. The host checks both UDP ports (51025), destination (10.0.0.2), registration, ARS and Motorola RF alias before translating the source to the reserved IP. This feature opens no UDP socket.

Start each sample with a distinct four-byte big-endian counter. Send those four bytes alone or use a total payload length of 16 to 416 bytes in 16-byte steps. For each zero-based index `i >= 4`, set `b[i] = (73*i + b[i%4]) mod 256`. Both ends check the pattern. The size limit applies to this diagnostic format. Radio delivery depends on the equipment and link.

Check `terminalReceived` on the authenticated radio endpoint. A link ACK can precede application checks. Each session counts a given counter once per 30 seconds, with room for 32 distinct counters in that window. Excess samples are dropped. Disconnecting or replacing the session clears the count. The values stay in memory and are excluded from telemetry and logs.

For a round-trip test only, set the separate root option `"TerminalEcho": true` with a host supporting replies. The gateway queues an exact copy for a ready, idle radio outside renewal. It waits 1.5 seconds and drops stale jobs. The host checks the most recent counter, length, pattern and eight-second window before addressing the reply to the configured PAN client. No automatic application retries. `terminalEcho` reports the latest echo job. An `air_ack` confirms only the radio hop. Check the source, port and returned bytes at the client to confirm end-to-end delivery. Leave echo off for receive-only operation.

With echo enabled, the authenticated radio endpoint exposes Unix timestamps in milliseconds. Use `terminalClockMS` to estimate the clock offset. For the latest accepted sample, `terminalRxMS` records receipt and `terminalTxMS` records the start of reply submission to the host (zero until submission). Their difference includes the intentional delay. Measure the full round trip on the client with a monotonic clock.

### Short receipts and one approved file

For four-byte application receipts, set `"TerminalAck": true` **instead of** `TerminalEcho`. Enabling both disables replies. The gateway returns only the initial four-byte token, with the same timing fields and lease checks. A short receipt can wait behind a location request until its original deadline. A busy channel, expiry or missing receipt may require a new token.

File reception requires all of the following additional settings.

- Append `/file` to the host binding, for example `FNETerminal=1000001@172.20.56.23/file`.
- Enable short receipts and set `TerminalFile` to a new absolute destination in a dedicated directory writable by the gateway. The filesystem must support hard links. Set `TerminalSHA256` to the expected lowercase hexadecimal digest. Use a single authorized terminal and a distinct destination per transfer.
- Keep the data non-sensitive. The transfer protocol provides no confidentiality. Neither the destination path nor configuration is provided by the sender over RF.

Each UDP payload is 352 bytes. In network byte order it carries a fresh 32-bit transaction token, eight ASCII bytes `P25F0001`, a 32-bit file size (1–1048576), an 8-bit rotation count, a zero-based 24-bit block index, the 32-byte SHA-256 digest and up to 300 bytes padded with zeroes to 300. A rotation count of zero preserves the original framing. With a compatible sender, a retry can rotate the padded 300-byte body left by the indicated number of bytes. The receiver reverses this before checking padding, duplicates and the digest.

With `P25F0001` the gateway acknowledges the next sequential block or an exact duplicate of an accepted block.

With `P25F0002` the receiver collects up to four blocks in any order within the current group. Replace the 24-bit index with a one-byte receipt request (0 or 1) and a 16-bit block index. Use a fresh token with the low four bits clear. Set the request on the last packet of a batch. The reply copies the upper 28 bits and sets bit `index % 4` for each accepted block in the group. Resend missing blocks only. If the reply is lost, repeat the requesting block with a fresh token. Groups start at multiples of four. Unused bits in the last group stay clear.

Use a new token on retry. The last complete receipt requires a matching digest and successful publication. An existing destination is never replaced. Intermediate receipts cover volatile data held in the current radio session. Resume within two minutes or restart at block zero. If the last receipt is lost, check the destination before starting again.

When a valid next block arrives before the previous file receipt has a radio ACK, the gateway sends a correlated P25D FINISH for that receipt only. This releases the previous transaction without synthesizing a radio ACK. The authenticated radio endpoint exposes session counts with `TerminalAck` enabled. `terminalBehindLocation` counts receipts queued during a location query, including the subset `terminalDuringLocationTX` while the transmission was still pending. `terminalExpired` counts all expired terminal reply jobs. `terminalSuperseded` counts file receipts retired by the next sequential block.

## Location requests

LRRP defaults to off. For an authorised radio, add a matching root-level entry such as `"LRRP": {"1000001":"N0AAA-7"}`. The ID and current callsign-SSID must match. APRS-IS is independent. The host must support a Motorola immediate request on UDP 4001. Clear radio traffic can be received by others.

Send an empty authenticated POST to `/api/v1/radios/1000001/location`. After HTTP 202, GET the same path without transmitting again. The radio must be ARS/TMS ready and outside renewal. A rate limit returns 429, an unavailable session 409 and missing permission or result 404.

`queued`, `sent` and `air_ack` report progress. Only `position` includes a `point` with `latitude` and `longitude`. The `received` timestamp records when the gateway received the report. It does not indicate the age of the GPS fix. Other outcomes include `gps_unavailable`, `insufficient_accuracy`, `unsupported_request`, `unsupported_report`, `radio_error` and `no_position`.

The timeout is 30 seconds. Requests must be at least one minute apart within a session. The single-report endpoint expires a result five minutes after submission, at session end or on the next request, whichever comes first. LRRP points stay out of SQLite, MQTT and APRS-IS. Voice positions follow a separate path.

### Scheduled polling

Polling is off by default. In Radios, open the radio details and select GPS polling. Choose 1–1440 minutes or turn the switch off. The first request becomes eligible after five seconds. The radio must have an active ARS and TMS session with at least 90 seconds left. TMS traffic, registration and pending status queries have priority. Missed intervals do not accumulate. A busy host skips the current attempt. The global location block pauses all schedules until unblocked.

Use `GET /api/v1/radios/{id}/location-schedule` for `Minutes`, `Next` (Unix seconds), `Paused`, and the current LRRP `State` and `Received` time without coordinates. Use PUT on the same endpoint with `{"Minutes":5,"Previous":0}` to start from off or `{"Minutes":0,"Previous":5}` to stop. Supply the previous interval from GET. A stale change returns 409. Disabling stops future polls. A request already transmitted may still receive a reply.

SQLite stores only the schedule, next deadline and station identity in `location_polls`. A restart preserves the schedule. Removing LRRP permission or changing the callsign-SSID invalidates it. Polling runs independently of the web panel.

### Map and tracks

With the web panel enabled, the gateway holds up to 64 LRRP fixes per authorised radio from the last 60 minutes in memory, even with no browser connected. A gateway restart, a global GPS block or loss of authorisation clears the affected tracks. This is separate from the single-report endpoint. Only an authenticated panel session can read `GET /panel/tracks`. Track samples are excluded from the overview, database, logs, MQTT and APRS-IS.

Open Map for all radios or select a radio below the map. Select a point to see its receipt time. Gaps separate missing reports. A grey marker indicates a stale position or an unavailable radio or GPS fix. The grid works offline. Enabling the optional OpenStreetMap layer sends visible tile requests from the browser according to the [tile usage policy](https://operations.osmfoundation.org/policies/tiles/). The tile provider can infer the viewed area and sees the browser IP and panel origin. Leaving Map turns off this layer.

[architecture]: https://github.com/sinty/P25DataGateway/blob/gh-pages/architecture.md
[radio-setup]: https://github.com/sinty/P25DataGateway/blob/gh-pages/radio-setup.md
