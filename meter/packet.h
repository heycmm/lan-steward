// Classic BPF restricts traffic before the AF_PACKET receive queue. A positive
// return is a snapshot length, never an instruction to deliver the full frame.
#ifndef STEWARD_PACKET_H
#define STEWARD_PACKET_H

#include <linux/filter.h>

static int attach_packet(int fd, const struct selection *sel)
{
    struct sock_filter code[2 * MAX_CLIENTS + 112];
    unsigned n = 0;
#define ST(op, val) code[n++] = (struct sock_filter)BPF_STMT((op), (val))
#define J(op, val, yes, no) code[n++] = (struct sock_filter)BPF_JUMP((op), (val), (yes), (no))
#define REJECT() ST(BPF_RET | BPF_K, 0)
#define NEED(op, val) do { J(BPF_JMP | (op), (val), 1, 0); REJECT(); } while (0)
#define SKIP_IF(op, val) do { J(BPF_JMP | (op), (val), 0, 1); REJECT(); } while (0)
    ST(BPF_LD | BPF_H | BPF_ABS, 12);
    NEED(BPF_JEQ | BPF_K, ETH_P_IP);
    ST(BPF_LD | BPF_B | BPF_ABS, 14);
    NEED(BPF_JGE | BPF_K, 0x45);
    SKIP_IF(BPF_JGT | BPF_K, 0x4f);
    ST(BPF_LD | BPF_H | BPF_ABS, 20);
    SKIP_IF(BPF_JSET | BPF_K, 0x3fff);

    // A = client and X = remote, regardless of traffic direction.
    ST(BPF_LD | BPF_W | BPF_ABS, SKF_AD_OFF + SKF_AD_PKTTYPE);
    J(BPF_JMP | BPF_JEQ | BPF_K, PACKET_HOST, 0, 4);
    ST(BPF_LD | BPF_W | BPF_ABS, 30);
    ST(BPF_MISC | BPF_TAX, 0);
    ST(BPF_LD | BPF_W | BPF_ABS, 26);
    ST(BPF_JMP | BPF_JA, 5);
    NEED(BPF_JEQ | BPF_K, PACKET_OUTGOING);
    ST(BPF_LD | BPF_W | BPF_ABS, 26);
    ST(BPF_MISC | BPF_TAX, 0);
    ST(BPF_LD | BPF_W | BPF_ABS, 30);
    for (unsigned i = 0; i < sel->count; i++) {
        J(BPF_JMP | BPF_JEQ | BPF_K, ntohl(sel->clients[i]), 0, 1);
        ST(BPF_JMP | BPF_JA, 2 * (sel->count - i - 1) + 1);
    }
    REJECT();
    n += routed_peer_filter(code + n, sel->routed);
    ST(BPF_MISC | BPF_TXA, 0);
    ST(BPF_ALU | BPF_AND | BPF_K, ntohl(sel->mask));
    SKIP_IF(BPF_JEQ | BPF_K, ntohl(sel->network));

    // Validate the advertised IPv4 length against the actual frame length.
    ST(BPF_LD | BPF_H | BPF_ABS, 16);
    ST(BPF_ALU | BPF_ADD | BPF_K, ETH_LEN);
    ST(BPF_MISC | BPF_TAX, 0);
    ST(BPF_LD | BPF_W | BPF_LEN, 0);
    NEED(BPF_JGE | BPF_X, 0);
    ST(BPF_LD | BPF_B | BPF_ABS, 23);
    J(BPF_JMP | BPF_JEQ | BPF_K, PROTO_TCP, 2, 0);
    NEED(BPF_JEQ | BPF_K, PROTO_UDP);
    ST(BPF_LDX | BPF_B | BPF_MSH, ETH_LEN);
    ST(BPF_LD | BPF_H | BPF_ABS, 16);
    NEED(BPF_JGE | BPF_X, 0);
    ST(BPF_ALU | BPF_SUB | BPF_X, 0);
    NEED(BPF_JGT | BPF_K, 8);
    for (unsigned port = 0; port <= 2; port += 2) {
        ST(BPF_LD | BPF_H | BPF_IND, ETH_LEN + port);
        SKIP_IF(BPF_JEQ | BPF_K, 53);
        SKIP_IF(BPF_JEQ | BPF_K, 853);
    }

    // Capture just the UDP header or the TCP prefix through data offset.
    ST(BPF_LD | BPF_B | BPF_ABS, 23);
    J(BPF_JMP | BPF_JEQ | BPF_K, PROTO_UDP, 0, 3);
    ST(BPF_MISC | BPF_TXA, 0);
    ST(BPF_ALU | BPF_ADD | BPF_K, ETH_LEN + UDP_PREFIX);
    ST(BPF_RET | BPF_A, 0);
    ST(BPF_LD | BPF_H | BPF_ABS, 16);
    ST(BPF_ALU | BPF_SUB | BPF_X, 0);
    NEED(BPF_JGT | BPF_K, 20);
    ST(BPF_MISC | BPF_TXA, 0);
    ST(BPF_ALU | BPF_ADD | BPF_K, ETH_LEN + TCP_PREFIX);
    ST(BPF_RET | BPF_A, 0);
#undef SKIP_IF
#undef NEED
#undef REJECT
#undef J
#undef ST
    struct sock_fprog filter = {.len = n, .filter = code};
    return setsockopt(fd, SOL_SOCKET, SO_ATTACH_FILTER, &filter, sizeof(filter));
}

struct bucket {
    struct flow key;
    __u64 bytes;
};

// The table is at most half full. A failed insert invalidates the entire period.
static int count_prefix(struct bucket *table, unsigned *used,
                        const __u8 *prefix, size_t size, int direction)
{
    if (size < IP_START || (direction != PACKET_HOST && direction != PACKET_OUTGOING))
        return 0;
    struct flow key = {0};
    unsigned pos = identify(prefix, direction == PACKET_HOST, &key);
    unsigned end = ETH_LEN + u16be(prefix + 16);
    unsigned header = prefix[23] == PROTO_UDP ? UDP_PREFIX : TCP_PREFIX;
    if (!pos || end <= pos || size != pos + header)
        return 0;
    unsigned bytes = payload(prefix + pos, end - pos, direction == PACKET_HOST, &key);
    if (!bytes)
        return 0;
    __u32 h = 2166136261u;
    for (size_t i = 0; i < sizeof(key); i++)
        h = (h ^ ((const __u8 *)&key)[i]) * 16777619u;
    for (unsigned probe = 0; probe < 2 * MAX_FLOWS; probe++) {
        struct bucket *b = &table[(h + probe) % (2 * MAX_FLOWS)];
        if (!b->bytes) {
            if (*used == MAX_FLOWS)
                return -1;
            b->key = key;
            ++*used;
        }
        if (memcmp(&b->key, &key, sizeof(key)) == 0) {
            b->bytes += bytes;
            return 0;
        }
    }
    return -1;
}
#endif
