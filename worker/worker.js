// This Worker brings tunnel-client and tunnel-server together. Both keep a WebSocket to it open, and it passes
// packets from one to the other. It cannot read them, because they are encrypted. The programs only use it
// until they have found a direct way. See docs/05-addresses.md.
import { DurableObject } from "cloudflare:workers";

// An address ends with /ROOM/client or /ROOM/server. Only who knows the public key can calculate ROOM.
export default {
  fetch(request, env) {
    const [, room] = new URL(request.url).pathname.match(/^\/([0-9a-f]{32})\/(client|server)$/) ?? [];
    if (!room || request.headers.get("Upgrade") !== "websocket") {
      return new Response("not found", { status: 404 });
    }
    return env.ROOMS.getByName(room).fetch(request);
  },
};

// Room is where the two programs meet. When nothing happens, Cloudflare lets it sleep and keeps the
// WebSockets open, so waiting costs nothing.
export class Room extends DurableObject {
  fetch(request) {
    const side = request.url.endsWith("/server") ? "server" : "client";
    const servers = this.ctx.getWebSockets("server");
    if (side === "server") {
      for (const old of servers) old.close(1000, "there is a newer connection"); // after a restart
    } else if (servers.length === 0) {
      return new Response("tunnel-server is not connected to the Worker", { status: 503 });
    }
    const [theirs, ours] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(ours, [side]);
    return new Response(null, { status: 101, webSocket: theirs });
  }

  webSocketMessage(from, packet) {
    if (!(packet.byteLength >= 18)) return; // too short, so it is not from our programs
    // The session number is at position 2 (docs/02-protocol.md). There can be several clients, because every
    // terminal window is one, and the number tells which one gets the answer. A client can use two at the
    // same time: the one of its session, and a new one that it asks for.
    const session = new DataView(packet).getBigUint64(2);
    if (this.ctx.getTags(from)[0] === "client") {
      const sessions = from.deserializeAttachment() ?? [];
      if (!sessions.includes(session)) from.serializeAttachment([session, ...sessions].slice(0, 2));
      for (const server of this.ctx.getWebSockets("server")) send(server, packet);
    } else {
      for (const client of this.ctx.getWebSockets("client")) {
        if (client.deserializeAttachment()?.includes(session)) send(client, packet);
      }
    }
  }
}

function send(to, packet) {
  try {
    to.send(packet);
  } catch {
    // It was closed just now, so the packet is lost. The programs send it again.
  }
}
