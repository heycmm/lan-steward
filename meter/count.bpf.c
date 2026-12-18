// Socket-local accounting only. Returning zero suppresses delivery to this
// packet socket, independently of forwarding and the host firewall.
#include <linux/bpf.h>
#include <linux/if_packet.h>
#include <bpf/bpf_helpers.h>
#include "flow.h"

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, MAX_CLIENTS);
    __type(key, __u32);
    __type(value, __u32);
} clients SEC(".maps");

struct flow_bank {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, MAX_FLOWS);
    __type(key, struct flow);
    __type(value, __u64);
};

struct flow_bank first SEC(".maps");
struct flow_bank second SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_ARRAY);
    __uint(max_entries, 1);
    __type(key, __u32);
    __type(value, __u32);
} active SEC(".maps");

// Slot zero counts in-flight writers. The other two record losses per bank.
struct {
    __uint(type, BPF_MAP_TYPE_ARRAY);
    __uint(max_entries, 3);
    __type(key, __u32);
    __type(value, __u64);
} status SEC(".maps");

static __always_inline int add(void *map, struct flow *key, __u64 bytes)
{
    __u64 *v = bpf_map_lookup_elem(map, key);
    if (!v) {
        __u64 zero = 0;
        bpf_map_update_elem(map, key, &zero, BPF_NOEXIST);
        v = bpf_map_lookup_elem(map, key);
        if (!v)
            return 0;
    }
    __sync_fetch_and_add(v, bytes);
    return 1;
}

SEC("socket")
int meter(struct __sk_buff *skb)
{
    __u8 frame[IP_START], transport[TCP_PREFIX] = {};
    struct flow key = {};
    __u32 type = skb->pkt_type;
    if (type != PACKET_HOST && type != PACKET_OUTGOING)
        return 0;
    if (bpf_skb_load_bytes(skb, 0, frame, sizeof(frame)))
        return 0;
    unsigned start = identify(frame, type == PACKET_HOST, &key);
    if (!start)
        return 0;
    __u32 *mask = bpf_map_lookup_elem(&clients, &key.client);
    if (!mask || !((key.client ^ key.remote) & *mask))
        return 0;
    unsigned end = ETH_LEN + u16be(frame + 16);
    if (end > skb->len)
        return 0;
    if (frame[23] == PROTO_UDP) {
        if (end <= start + 8 || bpf_skb_load_bytes(skb, start, transport, UDP_PREFIX))
            return 0;
    } else {
        if (end <= start + 20 || bpf_skb_load_bytes(skb, start, transport, TCP_PREFIX))
            return 0;
    }
    unsigned bytes = payload(transport, end - start, type == PACKET_HOST, &key);
    if (!bytes)
        return 0;

    __u32 zero = 0;
    __u64 *busy = bpf_map_lookup_elem(&status, &zero);
    __u32 *bank = bpf_map_lookup_elem(&active, &zero);
    if (!busy || !bank)
        return 0;
    __sync_fetch_and_add(busy, 1);
    __u32 which = *(volatile __u32 *)bank;
    int ok = which ? add(&second, &key, bytes) : add(&first, &key, bytes);
    if (!ok) {
        __u32 slot = which ? 2 : 1;
        __u64 *failed = bpf_map_lookup_elem(&status, &slot);
        if (failed)
            __sync_fetch_and_add(failed, 1);
    }
    __sync_fetch_and_add(busy, -1);
    return 0;
}

char _license[] SEC("license") = "GPL";
