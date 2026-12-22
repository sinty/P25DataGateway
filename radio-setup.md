# Set up a conventional P25 radio

This walkthrough follows a Motorola APX 6000 with APX Family CPS R33. Other firmware, feature sets and CPS releases may expose different choices. Confirm that the radio supports conventional packet data and TMS. Use an authorised test channel and ID. Keep the original codeplug private and save a backup before editing.

[Architecture and delivery sequence](architecture.md) · [Packet explorer](https://sinty.github.io/P25DataGateway/) · [Gateway configuration](https://github.com/sinty/P25DataGateway#readme)

## 1. Prepare the hotspot

Start with working duplex P25 voice. Keep a separate voice channel on the radio for rollback. Use a duplex MMDVM HAT and a compatible [MMDVMHost build](https://github.com/sinty/MMDVM-Host/tree/data/p25). The modem needs to handle consecutive writes without gaps for long texts.

Merge these settings into the existing sections. **The example enables RF replies** for a fictional subscriber. Replace the ID and NAC before use. Keep `FNEIds` empty during receive-only checks. On systems that regenerate the INI, verify the active configuration after restart.

```ini
[General]
Duplex=1

[DMR Id Lookup]
File=DMRIds.dat

[P25]
Enable=1
Id=1000001
NAC=293
RemoteGateway=0
FNEIds=1000001
FNEIPPool=10.25.0.10-10.25.0.41
FNEIPMotorola=1

[P25 Data Network]
Enable=1
GatewayPort=42030
```

- Match the effective host P25 `Id` to gateway `Node`. Match the radio's **Individual ID** to an entry in `FNEIds` and `Radios`. The example uses the same value for both roles. Use decimal IDs with no spaces in the comma-separated list. Reserve ID `2` for the service.
- Include the subscriber in the host lookup and the gateway's local `Directory`. With `SelfOnly=1`, another subscriber also needs a `WhiteList` entry. Packet replies require an idle channel and listen-only mode off. Leave the built-in `FNEARS`, `FNETMSProbe`, `FNETMSEcho` and `FNETMSRoute` switches off.
- Use [gateway.example.json](https://github.com/sinty/P25DataGateway/blob/main/gateway.example.json) as a starting point. Match `Port` to `GatewayPort`. Leave APRS-IS and LRRP disabled for initial testing. Start the gateway before the host. A Pi-Star supervisor must own the single host process that opens the modem.

## 2. Create a separate data channel in CPS

Follow the assignment chain from the zone entry to its conventional personality, ASTRO system and data profile. Copy the working voice settings into separate entries so a profile change cannot affect other channels.

| CPS area | Setting for the tested profile | Why it matters |
| --- | --- | --- |
| Data Configuration → Data Profiles → General | Type **Conventional**, Packet Data Mode **FNE** | The infrastructure handles registration and packet replies. Direct and Repeated are different modes. |
| Same profile | **Auto Generate IP Address** and **Auto Generate Target IP Address** on | The first controls the radio's source address. The second controls recipient addressing. Use `FNEIPMotorola=1` with the pool shown above. |
| Data Profiles → Features | **ARS Mode = Server**, **Automatic Registration Server Address = 10.0.0.2**, **Direct Location Registration** off | ARS runs inside the P25 network. Do not assign this address to the computer or substitute its LAN IP. |
| Conventional System → General | **System Type = ASTRO**, **Data Profile Selection** set to the new profile | Creating a profile alone leaves the channel unchanged. |
| Conventional System → Features | **CAI Data Registration** on, **Text Messaging Service** enabled | Allow a new message to ID `2`. With a restricted contact list, add the service destination. Make TMS accessible from the radio menu. |
| Conventional Personality | Select the new ASTRO system and the authorised Individual ID. Use clear packet data on an authorised clear test channel. | The gateway only handles the clear application formats described here. |
| Zone and channel | Select the new personality and the duplex frequency entry. Set **Direct** off, digital P25 C4FM, RX NAC and TX NAC equal to the host NAC. | Radio RX equals hotspot TX. Radio TX equals hotspot RX. `293` in the INI means hexadecimal `0x293`. |

**Before writing**, check both frequencies again. On the tested APX, changing the personality reset the selected frequency entry to simplex. Check the CPS validation report, write the codeplug and verify the selected channel by reading it back. A CONNECT with `0.0.0.0` can be normal with automatic addressing. Do not enter zero as a static IP.

For strict pooled addressing use `FNEIPMotorola=0` and make sure the radio actually uses its reserved source IP. Check reservations again after changing the order of `FNEIds`. For an optional immediate location request, enable the radio's location feature and separately permit the exact ID and callsign-SSID at the gateway. A GPS fix is unnecessary for messaging.

## 3. Check one layer at a time

Select the new channel on the powered radio. Leave it selected during registration. No voice PTT is required. Use the separate gateway panel or the authenticated local API under `/api/v1/`. Check only status fields when sharing diagnostics.

| Observation | Next check |
| --- | --- |
| `GET health` shows `host=false` | Compare Node, host P25 Id, TCP port and service order. Check that the host supports `[P25 Data Network]`. |
| No CONNECT in `P25_PDU` / `P25_FNE` events | Check the selected profile, CAI Data Registration, both RF directions, NAC and Direct mode. |
| CONNECT without a completed lease | Check lookup, `FNEIds`, SelfOnly, duplex, idle channel and a matching radio ACK for ACCEPT. A reservation alone does not establish a lease. |
| `registered=true` but `ars=false` | Check ARS Server mode, `10.0.0.2`, device ID, automatic addressing and the radio ACK for the ARS response on UDP 4005. |
| `ars=true` but `tms=false` | Look for a service probe, a link ACK and a separate four-byte UDP 4007 reply. The APX IP icon indicates user login. |
| `recovering=true` or expiry approaching | Check the system clocks, `expires` (Unix seconds), probe response and `renewed` event. Let recovery finish. An expired or explicitly disconnected session requires a fresh CONNECT. |
| `air_ack` without `delivered` | Match the TMS message ID and receipt. A link ACK alone cannot confirm delivery to the application. |

A ready radio shows `host=true` on health and `registered=true`, `ars=true`, `tms=true`, `recovering=false` and a future `expires` on `GET radios/1000001`. Substitute the actual subscriber ID.

On an isolated test system, use **TMS → Compose** to send `ECHO TEST` to **2**. Open the **new incoming** message in **TMS → Inbox → Sel**. The outgoing confirmation alone proves less than the returned text. Use Compose for subsequent checks because Reply may include a quotation.

## 4. Return to voice

Select the saved voice channel. To disable packet replies at the hotspot, clear `FNEIds` and set `Enable=0` in `[P25 Data Network]`, then restart the supervised host and verify the effective INI. Leave the independent `[P25 Network]` voice settings intact. Stopping only the application service does not clear host configuration or stored panel preferences.
