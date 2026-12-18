// AF_PACKET observes ingress before nftables. A routed client's link peer
// must therefore be checked independently on each capture socket.
#ifndef STEWARD_INSPECT_ROUTED_H
#define STEWARD_INSPECT_ROUTED_H

#include <linux/filter.h>
#include <linux/if_packet.h>

struct routed_peer {
    uint32_t client;
    uint64_t mac;
};

static int routed_peer_config(struct routed_peer *peer, uint32_t mask, uint32_t lan)
{
    const char *client = getenv("STEWARD_ROUTED_CLIENT");
    const char *mac = getenv("STEWARD_ROUTER_MAC");
    if (!client && !mac)
        return 0;
    if (!client || !mac || inet_pton(AF_INET, client, &peer->client) != 1 ||
        (peer->client & mask) == lan || strlen(mac) != 12 ||
        strspn(mac, "0123456789abcdef") != 12)
        return -1;
    uint32_t ip = ntohl(peer->client);
    if ((ip >> 24) != 10 && (ip >> 20) != 0xac1 && (ip >> 16) != 0xc0a8)
        return -1;
    peer->mac = strtoull(mac, NULL, 16);
    return !peer->mac || (peer->mac & (1ULL << 40)) ? -1 : 0;
}

// The accumulator holds a whitelisted client IP. Preserve X, which can
// carry the remote IPv4 address. The caller always reloads A afterwards.
static unsigned routed_peer_filter(struct sock_filter *dst, struct routed_peer peer)
{
    if (!peer.client)
        return 0;
    const struct sock_filter guard[] = {
        BPF_STMT(BPF_STX, 0),
        BPF_STMT(BPF_LD | BPF_W | BPF_ABS, SKF_AD_OFF + SKF_AD_PKTTYPE),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, PACKET_HOST, 0, 2),
        BPF_STMT(BPF_LDX | BPF_IMM, 6), // ingress Ethernet source
        BPF_STMT(BPF_JMP | BPF_JA, 1),
        BPF_STMT(BPF_LDX | BPF_IMM, 0), // egress Ethernet destination
        BPF_STMT(BPF_LD | BPF_W | BPF_IND, 0),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, (uint32_t)(peer.mac >> 16), 1, 0),
        BPF_STMT(BPF_RET | BPF_K, 0),
        BPF_STMT(BPF_LD | BPF_H | BPF_IND, 4),
        BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, (uint16_t)peer.mac, 1, 0),
        BPF_STMT(BPF_RET | BPF_K, 0),
        BPF_STMT(BPF_LDX | BPF_MEM, 0),
    };
    const unsigned count = sizeof(guard) / sizeof(guard[0]);
    dst[0] = (struct sock_filter)BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, ntohl(peer.client), 0, count);
    memcpy(dst + 1, guard, sizeof(guard));
    return count + 1;
}

#endif
