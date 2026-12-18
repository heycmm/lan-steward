CC ?= cc
CLANG ?= clang
CFLAGS ?= -O2 -Wall -Wextra -Werror

.PHONY: all clean
all: lan-meter

count.bpf.o: count.bpf.c flow.h
	$(CLANG) -target bpfel -O2 -g -Wall -Werror -c $< -o $@

lan-meter: meter.c packet.h flow.h inspect_routed.h count.bpf.o
	$(CC) $(CFLAGS) -std=gnu11 -o $@ meter.c -lbpf

NDPI_PREFIX ?= /usr
lan-inspect: inspect.c inspect_capture.h inspect_routed.h
	$(CC) $(CFLAGS) -std=gnu11 -isystem $(NDPI_PREFIX)/include/ndpi -o $@ inspect.c -L$(NDPI_PREFIX)/lib -lndpi

clean:
	rm -f lan-meter lan-inspect count.bpf.o
