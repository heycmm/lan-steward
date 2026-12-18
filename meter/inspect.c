// Passive, bounded, client-side handshake classification. No packet output.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <grp.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>
#include <ndpi_api.h>

static _Noreturn void invalid(const char *stage)
{
    fprintf(stderr, "lan-inspect: %s\n", stage);
    exit(EXIT_FAILURE);
}

static _Noreturn void fatal(const char *stage)
{
    fprintf(stderr, "lan-inspect: %s: %s\n", stage, strerror(errno));
    exit(EXIT_FAILURE);
}

#include "inspect_capture.h"

enum { SLOTS = 8192, WAYS = 4, PENDING = 256, HELLO_BYTES = 16384,
       HELLO_MS = 8000, UDP_MS = 90000, TCP_MS = 300000, HOST_SIZE = 254 };

struct tuple {
    uint32_t client, remote;
    uint16_t cport, rport;
    uint8_t mac[6], proto;
};

struct header_reader {
    unsigned col, length;
    int skip;
    char name[HOST_SIZE];
};

struct handshake {
    struct ndpi_flow_struct *dpi;
    struct header_reader http;
    uint32_t next;
    unsigned packets, bytes;
    int tls;
};

struct entry {
    struct tuple key;
    uint64_t started, last;
    uint32_t syn;
    struct handshake *pending;
};

struct sensor {
    struct ndpi_detection_module_struct *module;
    struct entry slots[SLOTS];
    unsigned pending;
};

static uint64_t monotonic_ms(void)
{
    struct timespec t;
    if (clock_gettime(CLOCK_MONOTONIC, &t))
        fatal("clock");
    return (uint64_t)t.tv_sec * 1000 + t.tv_nsec / 1000000;
}

static uint16_t read16(const unsigned char *p)
{
    return ((uint16_t)p[0] << 8) | p[1];
}

static int valid_name(char *name)
{
    size_t size = strlen(name), label = 0;
    if (size && name[size - 1] == '.')
        name[--size] = 0;
    if (!size || size >= HOST_SIZE || !strchr(name, '.'))
        return 0;
    int letters = 0;
    for (size_t i = 0; i < size; ++i) {
        char c = name[i];
        if (c >= 'A' && c <= 'Z')
            name[i] = c = c + 'a' - 'A';
        if (c == '.') {
            if (!label || name[i-1] == '-')
                return 0;
            label = 0;
            letters = 0;
            continue;
        }
        if (c >= 'a' && c <= 'z')
            letters++;
        else if (!(c >= '0' && c <= '9') && !(label && c == '-'))
            return 0;
        if (++label > 63)
            return 0;
    }
    return letters && name[size - 1] != '-';
}

static void emit(const struct tuple *k, const char *name)
{
    char src[INET_ADDRSTRLEN], dst[INET_ADDRSTRLEN];
    const uint8_t *m = k->mac;
    if (!inet_ntop(AF_INET, &k->client, src, sizeof(src)) ||
        !inet_ntop(AF_INET, &k->remote, dst, sizeof(dst)))
        fatal("format tuple");
    if (printf("{\"client\":\"%s\",\"remote\":\"%s\",\"proto\":%u,"
               "\"client_port\":%u,\"remote_port\":%u,"
               "\"mac\":\"%02x:%02x:%02x:%02x:%02x:%02x\",\"host\":\"%s\"}\n",
               src, dst, k->proto, k->cport, k->rport,
               m[0], m[1], m[2], m[3], m[4], m[5], name) < 0 || fflush(stdout))
        fatal("event pipe");
}

static void finish(struct sensor *s, struct entry *e)
{
    if (!e->pending)
        return;
    ndpi_free_flow(e->pending->dpi);
    free(e->pending);
    e->pending = NULL;
    --s->pending;
}

static void expire(struct sensor *s, uint64_t now)
{
    for (unsigned i = 0; i < SLOTS; ++i) {
        struct entry *e = &s->slots[i];
        if (e->pending && now - e->started >= HELLO_MS)
            finish(s, e);
    }
}

static struct entry *lookup(struct sensor *s, const struct tuple *key)
{
    uint32_t h = 2166136261u;
    const uint8_t *p = (const uint8_t *)key;
    for (size_t i = 0; i < sizeof(*key); i++)
        h = (h ^ p[i]) * 16777619u;
    struct entry *bucket = &s->slots[(h % (SLOTS / WAYS)) * WAYS], *oldest = bucket;
    for (unsigned i = 0; i < WAYS; i++) {
        if (memcmp(&bucket[i].key, key, sizeof(*key)) == 0)
            return &bucket[i];
        if (bucket[i].last < oldest->last)
            oldest = &bucket[i];
    }
    return oldest;
}

// Inspect only the Host field. Skip the request line and discard other fields
// byte-by-byte, including the contents of Authorization and Cookie headers.
static int read_host(struct header_reader *r, const uint8_t *data, size_t size)
{
    static const char field[] = "host:";
    for (size_t i = 0; i < size; i++) {
        uint8_t c = data[i];
        if (c == '\n') {
            if (!r->col)
                return -1;
            if (!r->skip && r->col >= sizeof(field)-1) {
                if (!r->length)
                    return -1;
                char *port = strchr(r->name, ':');
                if (port) {
                    *port++ = 0;
                    if (!*port || strspn(port, "0123456789") != strlen(port))
                        return -1;
                }
                return 1;
            }
            r->skip = 0;
            r->col = 0;
            continue;
        }
        if (c == '\r')
            continue;
        if (!r->skip && r->col < sizeof(field)-1) {
            if (c >= 'A' && c <= 'Z')
                c += 'a' - 'A';
            r->skip = c != (uint8_t)field[r->col];
        } else if (!r->skip && (r->length || (c != ' ' && c != '\t'))) {
            if (c < 33 || c > 126 || r->length >= sizeof(r->name)-1)
                return -1;
            r->name[r->length++] = c;
        }
        ++r->col;
    }
    return 0;
}

static void classify(struct sensor *s, struct entry *e, const uint8_t *ip,
                     unsigned size, uint64_t now)
{
    struct handshake *p = e->pending;
    if (!p->dpi) {
        p->dpi = ndpi_flow_malloc(SIZEOF_FLOW_STRUCT);
        if (!p->dpi)
            invalid("nDPI flow allocation failed");
        memset(p->dpi, 0, SIZEOF_FLOW_STRUCT);
    }
    struct ndpi_flow_input_info in = {.in_pkt_dir = NDPI_IN_PKT_DIR_C_TO_S,
                                      .seen_flow_beginning = NDPI_FLOW_BEGINNING_SEEN};
    ndpi_detection_process_packet(s->module, p->dpi, ip, size, now, &in);
    char *host = p->dpi->host_server_name;
    if (host[0]) {
        // Never classify a possibly truncated hostname.
        if (strnlen(host, sizeof(p->dpi->host_server_name)) < sizeof(p->dpi->host_server_name)-1 &&
            valid_name(host))
            emit(&e->key, host);
        finish(s, e);
    }
}

static void inspect(struct sensor *s, const uint8_t *frame, size_t cap, uint64_t now)
{
    if (cap < ETH_HLEN + 20 || (frame[6] & 1) || !memcmp(frame+6, "\0\0\0\0\0\0", 6))
        return;
    const uint8_t *ip = frame + ETH_HLEN;
    unsigned ihl = (ip[0] & 15u) * 4, size = read16(ip + 2);
    int tcp = ip[9] == IPPROTO_TCP;
    if (size < ihl + (tcp ? 20 : 8) || cap < ETH_HLEN + ihl + (tcp ? 20 : 8))
        return;
    const uint8_t *l4 = ip + ihl;
    unsigned header = tcp ? (l4[12] >> 4) * 4u : 8;
    if (header < (tcp ? 20u : 8u) || size < ihl + header || cap < ETH_HLEN + ihl + header)
        return;
    struct tuple key = {0};
    key.proto = ip[9];
    key.cport = read16(l4);
    key.rport = read16(l4 + 2);
    if (!key.cport || !key.rport || ip[16] == 0 || ip[16] == 127)
        return;
    memcpy(&key.client, ip + 12, 4);
    memcpy(&key.remote, ip + 16, 4);
    memcpy(key.mac, frame + 6, 6);
    int syn = tcp && (l4[13] & 0x12) == 2;
    uint32_t seq = 0;
    if (tcp) {
        memcpy(&seq, l4 + 4, sizeof(seq));
        seq = ntohl(seq);
    }
    struct entry *e = lookup(s, &key);
    int fresh = !e->last || now - e->last >= (tcp ? TCP_MS : UDP_MS) ||
        memcmp(&key, &e->key, sizeof(key)) || (syn && seq != e->syn);
    if (fresh) {
        if (tcp && !syn)
            return;
        finish(s, e);
        *e = (struct entry){.key = key, .started = now, .syn = seq};
        emit(&key, "");
        if (s->pending < PENDING) {
            e->pending = calloc(1, sizeof(*e->pending));
            if (!e->pending)
                fatal("allocate handshake");
            ++s->pending;
            e->pending->next = seq + 1;
            e->pending->http.skip = 1;
        }
    }
    e->last = now;
    struct handshake *p = e->pending;
    if (!p)
        return;
    const uint8_t *payload = l4 + header;
    unsigned bytes = size - ihl - header;
    if (!bytes)
        return;
    if (now - e->started >= HELLO_MS || ++p->packets > 12 ||
        p->bytes + bytes > HELLO_BYTES || size + ETH_HLEN > cap) {
        finish(s, e);
        return;
    }
    if (tcp) {
        seq += syn;
        if (seq != p->next)
            return;
        p->next += bytes;
        if (!p->bytes) {
            p->tls = payload[0] == 0x16;
            if (!p->tls && (payload[0] < 'A' || payload[0] > 'Z')) {
                finish(s, e);
                return;
            }
        }
        if (!p->tls) {
            p->bytes += bytes;
            int result = read_host(&p->http, payload, bytes);
            if (result > 0 && valid_name(p->http.name))
                emit(&key, p->http.name);
            if (result != 0)
                finish(s, e);
            return;
        }
    } else if (bytes < 1200 || (payload[0] & 0xc0) != 0xc0) {
        finish(s, e);
        return;
    }
    p->bytes += bytes;
    classify(s, e, ip, size, now);
}

int main(int argc, char **argv)
{
    const struct scope scope = parse_scope(argc, argv);
    int fd = capture(argv[1], &scope);
    struct rlimit no_core = {0, 0};
    if (setrlimit(RLIMIT_CORE, &no_core) ||
        prctl(PR_SET_NO_NEW_PRIVS, 1L, 0L, 0L, 0L) ||
        setgroups(0, NULL) || setresgid(10002, 10002, 10002) ||
        setresuid(10002, 10002, 10002) || prctl(PR_SET_DUMPABLE, 0L, 0L, 0L, 0L))
        fatal("drop privileges");
    struct sensor *s = calloc(1, sizeof(*s));
    if (!s)
        fatal("allocate flow table");
    s->module = ndpi_init_detection_module(NULL);
    if (!s->module || ndpi_finalize_initialization(s->module) != 0)
        invalid("initialize nDPI");
    if (puts("{\"ready\":true}") < 0 || fflush(stdout))
        fatal("ready event");
    struct pollfd p = {.fd = fd, .events = POLLIN};
    uint64_t sweep = monotonic_ms();
    for (;;) {
        int result = poll(&p, 1, 1000);
        if (result < 0 && errno == EINTR)
            continue;
        if (result < 0 || (p.revents & (POLLERR | POLLHUP | POLLNVAL)))
            fatal("packet socket");
        uint64_t now = monotonic_ms();
        if (now - sweep >= 1000) {
            expire(s, now);
            sweep = now;
        }
        if (!result)
            continue;
        uint8_t frame[FRAME_LIMIT];
        ssize_t size = recv(fd, frame, sizeof(frame), 0);
        if (size < 0) {
            if (errno == EINTR)
                continue;
            fatal("receive metadata");
        }
        inspect(s, frame, (size_t)size, now);
    }
}
