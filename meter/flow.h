// IPv4 over Ethernet, on the client leg of a one-armed gateway.
#ifndef STEWARD_FLOW_H
#define STEWARD_FLOW_H

#include <linux/types.h>

#define MAX_CLIENTS 256
#define MAX_FLOWS 8192
#define ETH_LEN 14
#define IP_START (ETH_LEN + 20)
#define PROTO_TCP 6
#define PROTO_UDP 17
#define TCP_PREFIX 13
#define UDP_PREFIX 8
#define MAX_PREFIX (ETH_LEN + 60 + TCP_PREFIX)

struct flow {
    __u32 client; // Both IPv4 addresses are in network byte order.
    __u32 remote;
    __u8 mac[6];
    __u8 proto;
    __u8 reserved;
    __u16 client_port; // Both ports are host-order and normalized to client direction.
    __u16 remote_port;
};

static inline __attribute__((always_inline)) unsigned u16be(const __u8 *p)
{
    return ((unsigned)p[0] << 8) | p[1];
}

// Return the offset of the transport header or zero for unsupported frames.
static inline __attribute__((always_inline)) unsigned
identify(const __u8 *frame, int upload, struct flow *key)
{
    if (u16be(frame + 12) != 0x0800 || frame[14] < 0x45 || frame[14] > 0x4f ||
        (u16be(frame + 20) & 0x3fff) ||
        (frame[23] != PROTO_TCP && frame[23] != PROTO_UDP))
        return 0;
    const __u8 *remote = frame + (upload ? 30 : 26);
    if (remote[0] == 0 || remote[0] == 127 || remote[0] >= 224)
        return 0;
    __builtin_memcpy(&key->client, frame + (upload ? 26 : 30), 4);
    __builtin_memcpy(&key->remote, remote, 4);
    __builtin_memcpy(key->mac, frame + (upload ? 6 : 0), 6);
    key->proto = frame[23];
    return ETH_LEN + (frame[14] & 15u) * 4u;
}

static inline __attribute__((always_inline)) unsigned
payload(const __u8 *transport, unsigned segment, int upload, struct flow *key)
{
    unsigned src = u16be(transport), dst = u16be(transport + 2);
    if (!src || !dst || src == 53 || dst == 53 || src == 853 || dst == 853)
        return 0;
    key->client_port = upload ? src : dst;
    key->remote_port = upload ? dst : src;
    if (key->proto == PROTO_UDP) {
        unsigned len = u16be(transport + 4);
        return len > 8 && len <= segment ? len - 8 : 0;
    }
    unsigned hdr = (transport[12] >> 4) * 4u;
    return hdr >= 20 && hdr < segment ? segment - hdr : 0;
}

#endif
