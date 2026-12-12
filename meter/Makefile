CC ?= cc
CLANG ?= clang
CFLAGS ?= -O2 -Wall -Wextra -Werror

.PHONY: all clean
all: lan-meter

count.bpf.o: count.bpf.c flow.h
	$(CLANG) -target bpfel -O2 -g -Wall -Werror -c $< -o $@

lan-meter: meter.c packet.h flow.h count.bpf.o
	$(CC) $(CFLAGS) -std=gnu11 -o $@ meter.c -lbpf

clean:
	rm -f lan-meter count.bpf.o
