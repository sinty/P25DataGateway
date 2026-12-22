// SPDX-License-Identifier: GPL-2.0-or-later
"use strict";

const byId = id => document.getElementById(id);
const hex = bytes => bytes.map(n => n.toString(16).toUpperCase().padStart(2, "0")).join(" ");
const word = n => [n >>> 8 & 255, n & 255];
const bits = bytes => bytes.map(n => n.toString(2).padStart(8, "0")).join(" ");
const radio = [10, 25, 0, 10], server = [10, 0, 0, 2];
const llid = [0x0f, 0x42, 0x41]; // Synthetic radio 1000001

// Same MSB-first checks as the host. A confirmed block omits its nine check bits.
function crc(bytes, width, polynomial, skipChecks = false) {
  let value = 0;
  for (let i = 0; i < bytes.length * 8; i++) {
    if (skipChecks && i >= 7 && i < 16) continue;
    const bit = bytes[i >> 3] >> (7 - i % 8);
    const feedback = ((value >>> (width - 1)) ^ bit) & 1;
    value = (value << 1) ^ (feedback ? polynomial : 0);
  }
  return (~value >>> 0) % (2 ** width);
}

function checksum(bytes) {
  let sum = 0;
  for (let i = 0; i < bytes.length; i += 2)
    sum += bytes[i] * 256 + (bytes[i + 1] || 0);
  while (sum > 65535) sum = (sum & 65535) + (sum >>> 16);
  return 65535 - sum;
}

const examples = [
  {
    id:"connect", name:"CONNECT", title:"Request a lease", up:true, ns:5,
    description:"The radio asks the fixed network equipment (FNE) for an address. The host checks the subscriber ID and its local access policy before replying.",
    registration:true, focus:"Requested IP",
    app:[["Operation", [0], "High nibble 0 requests a conventional packet data connection."],
         ["Radio ID", llid, "The embedded ID must match the logical link ID in the header."],
         ["Other fields", [0,0,0,0], "These four bytes are zero in this synthetic registration."],
         ["Requested IP", [0,0,0,0], "A zero address asks the host to assign an IP. In pool mode this radio receives its reservation in ACCEPT."]]
  },
  {
    id:"accept", name:"ACCEPT", title:"Offer an address", up:false, ns:0,
    description:"After acknowledging CONNECT, the host offers the reserved address. It waits for the radio to acknowledge ACCEPT before opening a lease.",
    registration:true, focus:"Assigned IP",
    app:[["Operation", [0x40], "High nibble 4 identifies ACCEPT."],
         ["Radio ID", llid, "This offer belongs to subscriber 1000001."],
         ["Other fields", [0,0,0,0], "The host clears these four bytes in ACCEPT."],
         ["Assigned IP", radio, "10.25.0.10 is the first slot in the sample pool. A reservation can exist while a radio is offline."]]
  },
  {
    id:"ack", name:"Link ACK", title:"Confirm the radio link", up:true, ack:true,
    description:"This response matches ACCEPT with N(S) 0. The host starts a one-hour lease and sends UP to the gateway. ARS and TMS still need to complete.",
    focus:"Response", app:[]
  },
  {
    id:"ars", name:"ARS registration", title:"Register the device", up:true, ns:6, port:4005,
    description:"Motorola Automatic Registration Service identifies the device to the application server. This example uses the assigned IP directly.",
    focus:"Device ID",
    app:[["ARS header", [0,12,0xf0,0x20,7], "Twelve bytes follow the length. The registration flags precede a seven-byte device ID."],
         ["Device ID", Array.from("1000001", c => c.charCodeAt(0)), "The seven ASCII digits must match the active LLID. A different ID fails validation."],
         ["Optional fields", [0,0], "Two empty length-prefixed fields complete this device registration."]]
  },
  {
    id:"probe", name:"TMS probe", title:"Check service availability", up:false, ns:1, port:4007,
    description:"After the radio acknowledges the ARS reply, the gateway checks Text Messaging Service availability. The radio must send a separate application response.",
    focus:"Service probe",
    app:[["Service probe", [0,3,0xf0,0,3], "The length covers three bytes. A four-byte service response such as 00 02 BF 00 inside the probe window establishes readiness."]]
  },
  {
    id:"text", name:"TMS text", title:"Send a short text", up:false, ns:2, port:4007,
    description:"The gateway sends a synthetic two-letter message from service ID 2. Compare the three-bit link sequence with the five-bit TMS message ID.",
    focus:"Message ID",
    app:[["TMS header", [0,10,0xe0,2], "Ten bytes follow the length. The sender address occupies two bytes."],
         ["Sender", [0x32,0], "The UTF-16LE digit 2 identifies the local service."],
         ["Message ID", [0x87,4], "The low five bits of 87 hex carry message ID 7. A matching receipt can arrive before the link ACK."],
         ["Text", [0x48,0,0x49,0], "HI occupies two UTF-16LE code units. The gateway limit is 200 units."]]
  },
  {
    id:"receipt", name:"TMS receipt", title:"Confirm application delivery", up:true, ns:0, port:4007,
    description:"The radio returns a receipt for message 7. The gateway correlates it with the outstanding text and records delivered. The operator may still be away.",
    focus:"Receipt ID",
    app:[["Receipt header", [0,3,0xbf,0], "This application receipt has one additional byte compared with a TMS service response."],
         ["Receipt ID", [7], "ID 7 matches the preceding text. If its link ACK is still pending, P25D FINISH releases the matching request."]]
  },
  {
    id:"lrrp", name:"LRRP request", title:"Request one location report", up:false, ns:3, port:4001,
    description:"An authorised operator can request one immediate Motorola location report. This optional service is disabled by default. A link ACK does not guarantee a fix.",
    focus:"Transaction ID",
    app:[["LRRP header", [5,6,0x22,4], "Immediate request, six bytes of content, transaction tag 22 hex and a four-byte identifier. Triggered tracking requests are excluded."],
         ["Transaction ID", [1,2,3,4], "A report must echo these four synthetic bytes. A matching reply can also report insufficient accuracy."]]
  }
];

function datagram(sample) {
  const app = sample.app.flatMap(field => field[1]);
  const src = sample.up ? radio : server, dst = sample.up ? server : radio;
  const length = app.length + 8;
  const ip = [0x45,0,...word(20 + length),0,1,0,0,64,17,0,0,...src,...dst];
  ip.splice(10, 2, ...word(checksum(ip)));
  const udp = [...word(sample.port),...word(sample.port),...word(length),0,0];
  const check = checksum([...src,...dst,0,17,...word(length),...udp,...app]);
  udp.splice(6, 2, ...word(check || 65535));
  return [
    ["IPv4", ip.slice(0,12), "IPv4, 20-byte header, total length " + (20 + length) + " bytes, no fragmentation, TTL 64 and protocol 17 (UDP). The last two bytes check the IP header."],
    ["Source", src, "Source address " + src.join(".") + " inside the radio network."],
    ["Destination", dst, "Destination " + dst.join(".") + ". The service address 10.0.0.2 belongs only inside the datagram."],
    ["UDP", udp, "Both ports are " + sample.port + ". This " + length + "-byte UDP datagram includes its eight-byte header and a checksum over the pseudo-header, UDP header and data."],
    ...sample.app
  ];
}

function packet(sample) {
  const body = sample.port ? datagram(sample) : [...sample.app];
  const data = body.flatMap(field => field[1]);
  const count = sample.ack ? 0 : Math.ceil((data.length + 4) / 16);
  const pad = count ? count * 16 - data.length - 4 : 0;
  if (pad) {
    const zeros = Array(pad).fill(0);
    data.push(...zeros);
    body.push(["Padding", zeros, "Remove these " + pad + " fill bytes after checking the packet CRC."]);
  }
  if (count) {
    const check = crc(data, 32, 0x04c11db7);
    const bytes = [...word(check >>> 16), ...word(check)];
    body.push(["CRC-32", bytes, "The final four bytes cover the reassembled data and padding. A failed check prevents delivery."]);
    data.push(...bytes);
  }
  const header = [
    ["Format", [sample.ack ? 3 : sample.up ? 0x56 : 0x76], sample.ack ?
      "The low five bits select response format 03 hex. This radio response has no data blocks." :
      "The low five bits select confirmed format 16 hex. Bit 6 requests confirmation. Bit 5 distinguishes host-to-radio from radio-to-host traffic."],
    sample.ack ? ["Response", [8], "Class 0, type 1 is a positive link ACK. The three low bits match ACCEPT sequence 0. This field replaces the data SAP."] :
      ["SAP", [sample.registration ? 0xe0 : 0xc4], "The low six bits select the service access point. " + (sample.registration ? "20 hex carries conventional registration." : "04 hex carries the IP datagram.")],
    ["MFID", [sample.port ? 0 : 0x90], sample.port ? "Standard manufacturer identifier in this data header. The UDP payload can still be vendor-specific." : "Motorola manufacturer identifier in this example. The host echoes the CONNECT identifier in ACCEPT."],
    ["LLID", llid, "Logical link ID 1000001 in three bytes, most significant byte first. It identifies the subscriber on this link."],
    ["Blocks", [128 + count], sample.ack ? "The low seven bits are zero. This ACK ends after its header." : "The full-message flag is set. The low seven bits count " + count + " following data block(s)."],
    ["Pad", [pad], sample.ack ? "Unused in this response." : "The low five bits count " + pad + " padding bytes before CRC-32."],
    ["Sequence", [sample.ack ? 0 : 0x88 | sample.ns << 4], sample.ack ? "The response carries the acknowledged sequence in byte 1." : "SYN is set. Bits 6–4 carry N(S) " + sample.ns + ". The low nibble marks the last fragment with fragment number zero."],
    ["Offset", [0], sample.ack ? "Unused in this response." : "The low six bits select a zero data header offset for this example."]
  ];
  const check = crc(header.flatMap(field => field[1]), 16, 0x1021);
  header.push(["CRC-16", word(check), "The host checks the first ten header bytes before trusting the format or block count."]);
  const blocks = [];
  for (let i = 0; i < count; i++) {
    const block = [i << 1, 0, ...data.slice(i * 16, i * 16 + 16)];
    const check = crc(block, 9, 0x059, true);
    block[0] |= check >> 8;
    block[1] = check & 255;
    blocks.push(block);
  }
  return {header, body, blocks};
}

function button(parent, label, onClick) {
  const element = document.createElement("button");
  element.textContent = label;
  element.addEventListener("click", () => onClick(element));
  parent.append(element);
  return element;
}

function fields(id, values, focus) {
  const container = byId(id);
  container.replaceChildren();
  let offset = 0;
  for (const [label, bytes, explanation] of values) {
    const where = (id === "header" ? "Header" : "Body") + " · " +
      (bytes.length > 1 ? "bytes " + offset + "–" + (offset + bytes.length - 1) : "byte " + offset);
    const element = button(container, label, selected => {
      document.querySelectorAll(".fields button").forEach(b => b.setAttribute("aria-pressed", b === selected));
      byId("field").textContent = label + " · " + where;
      byId("bits").textContent = bits(bytes);
      byId("meaning").textContent = explanation;
    });
    element.setAttribute("aria-pressed", false);
    const code = document.createElement("code");
    code.textContent = hex(bytes);
    element.prepend(code);
    if (label === focus) element.click();
    offset += bytes.length;
  }
}

function show(sample) {
  const {header, body, blocks} = packet(sample);
  for (const b of byId("examples").children) b.setAttribute("aria-pressed", b.dataset.id === sample.id);
  byId("name").textContent = sample.title;
  byId("direction").textContent = sample.up ? "Radio → Host" : "Host → Radio";
  byId("description").textContent = sample.description;
  byId("stats").replaceChildren();
  for (const value of [sample.ack ? "Response" : "Confirmed", "LLID 1000001",
    sample.port ? "UDP " + sample.port : sample.ack ? "ACK 0" : "SAP 0x20",
    blocks.length + (blocks.length === 1 ? " block" : " blocks")]) {
    const span = document.createElement("span");
    span.textContent = value;
    byId("stats").append(span);
  }
  fields("header", header, sample.focus);
  fields("body", body, sample.focus);
  byId("payload").hidden = !blocks.length;
  byId("size").textContent = (blocks.length * 16) + " bytes · hex";
  byId("air").textContent = "The 12-byte header uses rate 1/2 trellis coding. " +
    (blocks.length ? "Each rate 3/4 block below contains a seven-bit serial and CRC-9 in its first two bytes, then 16 data bytes. " : "") +
    "The coded header and data occupy " + (196 * (blocks.length + 1)) + " bits before status symbols and framing.";
  byId("blocks").replaceChildren();
  blocks.forEach((block, i) => {
    const line = document.createElement("code");
    line.textContent = "Block " + i + "  ·  " + hex(block);
    byId("blocks").append(line);
  });
}

examples.forEach((sample, i) => {
  const item = button(byId("examples"), sample.name, () => {
    show(sample);
    history.replaceState(null, "", "#" + sample.id);
  });
  item.dataset.id = sample.id;
  const number = document.createElement("span");
  number.textContent = String(i + 1).padStart(2, "0");
  item.prepend(number);
});
function selectHash() {
  const sample = examples.find(example => example.id === location.hash.slice(1));
  if (sample || !byId("name").textContent) show(sample || examples[0]);
}
window.addEventListener("hashchange", selectHash);
selectHash();

let missing = 5;
function updateRetry() {
  const requested = [];
  Array.from(byId("serials").children).forEach((item, i) => {
    const lost = Boolean(missing & (1 << i));
    if (lost) requested.push(i);
    item.setAttribute("aria-pressed", lost);
    item.setAttribute("aria-label", "Block " + i + " missing");
  });
  byId("mask").textContent = hex([255 ^ missing, ...Array(7).fill(255)]);
  byId("action").textContent = missing ?
    "Repeat " + (requested.length === 1 ? "block " : "blocks ") + requested.join(", ") + ". Keep the original serial numbers." :
    "No missing blocks. If the packet CRC passes, send an ACK instead of a retry map.";
}
for (let i = 0; i < 8; i++) {
  button(byId("serials"), i, () => {
    missing ^= 1 << i;
    updateRetry();
  });
}
byId("reset").onclick = () => { missing = 5; updateRetry(); };
updateRetry();
