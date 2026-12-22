// Bounded interval counters for a dedicated Ethernet gateway. No packet output.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <bpf/bpf.h>
#include <bpf/libbpf.h>
#include <errno.h>
#include <linux/if_ether.h>
#include <linux/if_packet.h>
#include <net/if.h>
#include <poll.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/timerfd.h>
#include <time.h>
#include <unistd.h>

#include "flow.h"
#include "inspect_routed.h"

struct selection {
    struct routed_peer routed;
    __u32 clients[MAX_CLIENTS], network, mask;
    unsigned count;
};

#include "packet.h"

// Embed the complete ELF so the runtime never loads a separate program file.
__asm__(".pushsection .rodata\n"
        ".balign 8\n"
        ".global meter_begin\n"
        "meter_begin:\n"
        ".incbin \"count.bpf.o\"\n"
        ".global meter_end\n"
        "meter_end:\n"
        ".popsection\n");
extern const unsigned char meter_begin[], meter_end[];

struct backend {
    struct bpf_object *object;
    int bank[2], active, status;
    __u32 current;
};

static _Noreturn void fail(const char *stage)
{
    fprintf(stderr, "lan-meter: %s: %s\n", stage, strerror(errno));
    exit(EXIT_FAILURE);
}

static _Noreturn void usage(void)
{
    fputs("usage: lan-meter ebpf|packet IFACE LAN_CIDR CLIENT1 [CLIENT2 ...]\n", stderr);
    exit(EXIT_FAILURE);
}

static struct selection parse(int argc, char **argv)
{
    if (argc < 5 || argc > 4 + MAX_CLIENTS ||
        (strcmp(argv[1], "ebpf") && strcmp(argv[1], "packet")))
        usage();
    char address[INET_ADDRSTRLEN];
    const char *slash = strchr(argv[3], '/');
    if (!slash || (size_t)(slash - argv[3]) >= sizeof(address) || !slash[1] ||
        strspn(slash + 1, "0123456789") != strlen(slash + 1))
        usage();
    size_t len = (size_t)(slash - argv[3]);
    memcpy(address, argv[3], len);
    address[len] = '\0';
    unsigned long bits = strtoul(slash + 1, NULL, 10);
    struct selection s = {0};
    if (bits < 1 || bits > 30 || inet_pton(AF_INET, address, &s.network) != 1)
        usage();
    s.mask = htonl(UINT32_MAX << (32 - bits));
    s.network &= s.mask;
    if (routed_peer_config(&s.routed, s.mask, s.network) ||
        (s.routed.client && strcmp(argv[1], "packet")))
        usage();
    for (int i = 4; i < argc; i++) {
        __u32 addr;
        if (inet_pton(AF_INET, argv[i], &addr) != 1 ||
            ((addr & s.mask) != s.network && (!s.routed.client || addr != s.routed.client)) ||
            addr == s.network || addr == (s.network | ~s.mask))
            usage();
        unsigned first = ntohl(addr) >> 24;
        if (!first || first == 127 || first >= 224)
            usage();
        for (unsigned j = 0; j < s.count; j++)
            if (s.clients[j] == addr)
                usage();
        s.clients[s.count++] = addr;
    }
    return s;
}

static int map_fd(struct bpf_object *obj, const char *name)
{
    int fd = bpf_object__find_map_fd_by_name(obj, name);
    if (fd < 0)
        fail("locate eBPF map");
    return fd;
}

static struct backend attach_ebpf(int fd, const struct selection *s)
{
    struct backend b = {0};
    b.object = bpf_object__open_mem(meter_begin,
        (uintptr_t)meter_end - (uintptr_t)meter_begin, NULL);
    if (!b.object)
        fail("open embedded eBPF filter");
    if (bpf_object__load(b.object))
        fail("load eBPF filter (check BPF permission, kernel and memlock)");
    int clients = map_fd(b.object, "clients");
    b.active = map_fd(b.object, "active");
    b.status = map_fd(b.object, "status");
    b.bank[0] = map_fd(b.object, "first");
    b.bank[1] = map_fd(b.object, "second");
    for (unsigned i = 0; i < s->count; i++)
        if (bpf_map_update_elem(clients, &s->clients[i], &s->mask, BPF_NOEXIST))
            fail("load eBPF client list");
    struct bpf_program *prog = bpf_object__find_program_by_name(b.object, "meter");
    if (!prog)
        fail("locate eBPF socket program");
    int program = bpf_program__fd(prog);
    if (setsockopt(fd, SOL_SOCKET, SO_ATTACH_BPF, &program, sizeof(program)))
        fail("attach eBPF socket filter");
    return b;
}

// Switch banks before draining. In-flight writers enter the counter before
// choosing a bank. If a quiet point cannot be observed, discard this interval.
static int drain(struct backend *b, struct bucket *rows)
{
    __u32 zero = 0, old = b->current, slot = old + 1;
    b->current ^= 1u;
    if (bpf_map_update_elem(b->active, &zero, &b->current, BPF_EXIST))
        fail("switch eBPF interval");
    __u64 busy, losses, clear = 0;
    for (int i = 0; ; i++) {
        if (bpf_map_lookup_elem(b->status, &zero, &busy))
            fail("read eBPF writer status");
        if (!busy || i == 100)
            break;
        const struct timespec delay = {.tv_nsec = 100000};
        nanosleep(&delay, NULL);
    }
    if (bpf_map_lookup_elem(b->status, &slot, &losses) ||
        bpf_map_update_elem(b->status, &slot, &clear, BPF_EXIST))
        fail("read eBPF drop counter");
    int fd = b->bank[old];
    unsigned n = 0;
    struct flow key, next;
    int more = bpf_map_get_next_key(fd, NULL, &key);
    while (more == 0) {
        if (n == MAX_FLOWS) {
            errno = EOVERFLOW;
            fail("draining eBPF table");
        }
        more = bpf_map_get_next_key(fd, &key, &next);
        if (more && errno != ENOENT)
            fail("iterate eBPF table");
        rows[n].key = key;
        if (bpf_map_lookup_elem(fd, &key, &rows[n].bytes) || bpf_map_delete_elem(fd, &key))
            fail("drain eBPF counter");
        n++;
        if (!more)
            key = next;
    }
    if (!n && errno != ENOENT)
        fail("read eBPF table");
    return !busy && !losses;
}

static int receive_batch(int fd, struct bucket *rows, unsigned *used)
{
    int ok = 1;
    // Drain a generous burst per poll so a backed-up socket queue does not
    // spill across the next one-second boundary at high packet rates.
    for (int i = 0; i < 4096; i++) {
        __u8 prefix[MAX_PREFIX];
        struct sockaddr_ll addr = {0};
        socklen_t len = sizeof(addr);
        ssize_t size = recvfrom(fd, prefix, sizeof(prefix), MSG_DONTWAIT,
                                (struct sockaddr *)&addr, &len);
        if (size < 0) {
            if (errno == EAGAIN || errno == EINTR)
                break;
            if (errno == ENOBUFS)
                return 0;
            fail("receive filtered packet headers");
        }
        if (count_prefix(rows, used, prefix, (size_t)size, addr.sll_pkttype))
            ok = 0;
    }
    return ok;
}

static void emit(const struct bucket *rows, int ok, long long stamp)
{
    int comma = 0;
    printf("{\"ok\":%s,\"at\":%lld,\"rows\":[", ok ? "true" : "false", stamp);
    for (unsigned i = 0; ok && i < 2 * MAX_FLOWS; i++) {
        if (!rows[i].bytes)
            continue;
        char client[INET_ADDRSTRLEN], remote[INET_ADDRSTRLEN];
        const struct flow *key = &rows[i].key;
        if (!inet_ntop(AF_INET, &key->client, client, sizeof(client)) ||
            !inet_ntop(AF_INET, &key->remote, remote, sizeof(remote)))
            fail("format sample");
        const __u8 *mac = key->mac;
        printf("%s{\"client\":\"%s\",\"remote\":\"%s\","
               "\"proto\":%u,\"client_port\":%u,\"remote_port\":%u,"
               "\"mac\":\"%02x:%02x:%02x:%02x:%02x:%02x\",\"bytes\":%llu}",
               comma ? "," : "", client, remote, key->proto, key->client_port,
               key->remote_port, mac[0], mac[1], mac[2],
               mac[3], mac[4], mac[5], (unsigned long long)rows[i].bytes);
        comma = 1;
    }
    puts("]}");
    if (fflush(stdout) || ferror(stdout))
        fail("write sample");
}

int main(int argc, char **argv)
{
    const struct selection s = parse(argc, argv);
    int use_bpf = !strcmp(argv[1], "ebpf");
    unsigned iface = if_nametoindex(argv[2]);
    if (!iface)
        fail("resolve interface");
    signal(SIGPIPE, SIG_IGN);
    struct bucket *rows = calloc(2 * MAX_FLOWS, sizeof(*rows));
    if (!rows)
        fail("allocate flow table");

    // Protocol zero keeps reception disabled until the filter is attached.
    int fd = socket(AF_PACKET, SOCK_RAW | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    if (fd < 0)
        fail("open AF_PACKET socket (check NET_RAW)");
    struct backend b = {0};
    if (use_bpf) {
        b = attach_ebpf(fd, &s);
    } else {
        int buffer = 1 << 20;
        if (setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &buffer, sizeof(buffer)))
            fail("limit receive buffer");
        if (attach_packet(fd, &s))
            fail("attach classic socket filter");
    }
    int lock = 1;
    if (setsockopt(fd, SOL_SOCKET, SO_LOCK_FILTER, &lock, sizeof(lock)))
        fail("lock socket filter");
    struct sockaddr_ll addr = {
        .sll_family = AF_PACKET, .sll_ifindex = (int)iface, .sll_protocol = htons(ETH_P_ALL)
    };
    if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)))
        fail("bind filtered socket");
    int clock = timerfd_create(CLOCK_MONOTONIC, TFD_CLOEXEC);
    // Place the first tick in the middle of the next wall second. Keep
    // subsequent windows monotonic so scheduling jitter rarely splits a tick.
    struct timespec wall;
    if (clock < 0 || clock_gettime(CLOCK_REALTIME, &wall))
        fail("sample clock");
    const long start_ns = 1500000000L - wall.tv_nsec;
    const struct itimerspec tick = {
        .it_value = {.tv_sec = start_ns / 1000000000L, .tv_nsec = start_ns % 1000000000L},
        .it_interval = {.tv_sec = 1}
    };
    if (timerfd_settime(clock, 0, &tick, NULL))
        fail("arm one-second interval");
    struct pollfd fds[] = {
        {.fd = fd, .events = use_bpf ? 0 : POLLIN},
        {.fd = clock, .events = POLLIN}
    };
    int ok = 1;
    unsigned used = 0;
    long long ticks = 0;
    emit(rows, ok, (long long)wall.tv_sec);
    for (;;) {
        if (poll(fds, 2, -1) < 0) {
            if (errno == EINTR)
                continue;
            fail("poll meter");
        }
        if ((fds[0].revents | fds[1].revents) & (POLLERR | POLLHUP | POLLNVAL)) {
            errno = EIO;
            fail("meter socket or clock unavailable");
        }
        if (fds[0].revents & POLLIN)
            ok &= receive_batch(fd, rows, &used);
        if (fds[1].revents & POLLIN) {
            uint64_t elapsed;
            if (read(clock, &elapsed, sizeof(elapsed)) != (ssize_t)sizeof(elapsed))
                fail("read interval clock");
            if (elapsed > 3600) {
                errno = EOVERFLOW;
                fail("read interval clock");
            }
            ticks += (long long)elapsed;
            if (use_bpf)
                ok &= drain(&b, rows);
            struct tpacket_stats stats = {0};
            socklen_t len = sizeof(stats);
            if (getsockopt(fd, SOL_PACKET, PACKET_STATISTICS, &stats, &len))
                fail("read packet loss counter");
            // Stamp the expected wall second from the monotonic tick count.
            // Emission delay must not turn one interval into a repeated or
            // skipped timestamp; elapsed > 1 still marks a genuine overrun.
            emit(rows, ok && elapsed == 1 && !stats.tp_drops, (long long)wall.tv_sec + ticks);
            memset(rows, 0, 2 * MAX_FLOWS * sizeof(*rows));
            used = 0;
            ok = 1;
        }
    }
}
