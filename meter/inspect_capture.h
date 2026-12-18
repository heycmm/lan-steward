// Keep the raw socket local to one interface and explicitly configured clients.
#ifndef STEWARD_INSPECT_CAPTURE_H
#define STEWARD_INSPECT_CAPTURE_H

#include <linux/filter.h>
#include <linux/if_ether.h>
#include <linux/if_packet.h>
#include <net/if.h>

#include "inspect_routed.h"

enum { CLIENTS = 256, FRAME_LIMIT = 16640 };

struct scope {
    struct routed_peer routed;
    uint32_t mask, lan;
    uint32_t clients[CLIENTS];
    size_t count;
};

static struct scope parse_scope(int argc, char **argv)
{
    struct scope s = {0};
    if (argc < 4 || argc > 3 + CLIENTS)
        invalid("expected IFACE LAN_CIDR CLIENT_IP...");
    const char *sep = strchr(argv[2], '/');
    if (!sep || sep - argv[2] >= INET_ADDRSTRLEN || !sep[1] ||
        strspn(sep + 1, "0123456789") != strlen(sep + 1))
        invalid("invalid LAN address");
    char text[INET_ADDRSTRLEN] = {0};
    memcpy(text, argv[2], sep - argv[2]);
    unsigned long bits = strtoul(sep + 1, NULL, 10);
    uint32_t local;
    if (!bits || bits > 30 || inet_pton(AF_INET, text, &local) != 1)
        invalid("invalid LAN prefix");
    s.mask = htonl(UINT32_MAX << (32 - bits));
    s.lan = local & s.mask;
    if (routed_peer_config(&s.routed, s.mask, s.lan))
        invalid("invalid routed client or router MAC");
    for (int i = 3; i < argc; i++) {
        uint32_t addr;
        if (inet_pton(AF_INET, argv[i], &addr) != 1 ||
            ((addr & s.mask) != s.lan && (!s.routed.client || addr != s.routed.client)) ||
            addr == s.lan || addr == (s.lan | ~s.mask) || addr == local)
            invalid("client must be a LAN peer or the routed client");
        s.clients[s.count++] = addr;
    }
    return s;
}

static int capture(const char *iface, const struct scope *scope)
{
    unsigned index = if_nametoindex(iface);
    if (!index)
        fatal("interface lookup");
    int fd = socket(AF_PACKET, SOCK_RAW | SOCK_CLOEXEC, 0);
    if (fd < 0)
        fatal("socket open");
    struct sock_filter insn[2 * CLIENTS + 112];
    unsigned n = 0;
#define ST(op,val) insn[n++] = (struct sock_filter)BPF_STMT((op),(val))
#define J(op,v,y,no) insn[n++] = (struct sock_filter)BPF_JUMP(BPF_JMP | (op) | BPF_K,(v),(y),(no))
#define DROP() ST(BPF_RET | BPF_K, 0)
#define NEED(op,v) do { J(op,v,1,0); DROP(); } while (0)
#define SKIP(op,v) do { J(op,v,0,1); DROP(); } while (0)
    ST(BPF_LD | BPF_W | BPF_ABS, SKF_AD_OFF + SKF_AD_PKTTYPE);
    NEED(BPF_JEQ, PACKET_HOST);
    ST(BPF_LD | BPF_H | BPF_ABS, 12);
    NEED(BPF_JEQ, ETH_P_IP);
    ST(BPF_LD | BPF_B | BPF_ABS, 14);
    NEED(BPF_JGE, 0x45);
    SKIP(BPF_JGE, 0x50);
    ST(BPF_LD | BPF_H | BPF_ABS, 20);
    SKIP(BPF_JSET, 0x3fff);
    ST(BPF_LD | BPF_W | BPF_ABS, 26);
    for (unsigned i = 0; i < scope->count; ++i) {
        J(BPF_JEQ, ntohl(scope->clients[i]), 0, 1);
        ST(BPF_JMP | BPF_JA, 2 * (scope->count - i - 1) + 1);
    }
    DROP();
    n += routed_peer_filter(insn + n, scope->routed);
    ST(BPF_LD | BPF_W | BPF_ABS, 30);
    SKIP(BPF_JGE, 0xe0000000u);
    ST(BPF_ALU | BPF_AND | BPF_K, ntohl(scope->mask));
    SKIP(BPF_JEQ, ntohl(scope->lan));
    ST(BPF_LDX | BPF_B | BPF_MSH, 14);
    for (unsigned i = 14; i <= 16; i += 2) {
        ST(BPF_LD | BPF_H | BPF_IND, i);
        SKIP(BPF_JEQ, 53);
        SKIP(BPF_JEQ, 853);
    }
    ST(BPF_LD | BPF_B | BPF_ABS, 23);
    J(BPF_JEQ, IPPROTO_TCP, 6, 0);
    NEED(BPF_JEQ, IPPROTO_UDP);
    // Short-header UDP packets need only the tuple for the idle timeout.
    ST(BPF_LD | BPF_B | BPF_IND, 22);
    J(BPF_JGE, 0xc0, 0, 1);
    ST(BPF_RET | BPF_K, FRAME_LIMIT);
    ST(BPF_RET | BPF_K, 14 + 60 + 8);
    // Ignore pure ACKs. SYNs, including fast open, start a new generation.
    ST(BPF_LD | BPF_B | BPF_IND, 27);
    J(BPF_JSET, 2, 0, 1);
    ST(BPF_RET | BPF_K, FRAME_LIMIT);
    ST(BPF_LD | BPF_B | BPF_IND, 26);
    ST(BPF_ALU | BPF_AND | BPF_K, 0xf0);
    ST(BPF_ALU | BPF_RSH | BPF_K, 2);
    ST(BPF_ALU | BPF_ADD | BPF_X, 0);
    ST(BPF_MISC | BPF_TAX, 0);
    ST(BPF_LD | BPF_H | BPF_ABS, 16);
    insn[n++] = (struct sock_filter)BPF_JUMP(BPF_JMP | BPF_JGT | BPF_X, 0, 1, 0);
    DROP();
    ST(BPF_RET | BPF_K, FRAME_LIMIT);
#undef SKIP
#undef NEED
#undef DROP
#undef J
#undef ST
    const struct sock_fprog filter = {.len = n, .filter = insn};
    const int one = 1;
    const int rcvbuf = 1 << 20;
    if (setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &rcvbuf, sizeof(rcvbuf)) ||
        setsockopt(fd, SOL_SOCKET, SO_ATTACH_FILTER, &filter, sizeof(filter)) ||
        setsockopt(fd, SOL_SOCKET, SO_LOCK_FILTER, &one, sizeof(one)))
        fatal("lock packet filter");
    struct sockaddr_ll address = {.sll_family = AF_PACKET, .sll_ifindex = (int)index,
                                  .sll_protocol = htons(ETH_P_IP)};
    if (bind(fd, (struct sockaddr *)&address, sizeof(address)) < 0)
        fatal("bind packet filter");
    return fd;
}
#endif
