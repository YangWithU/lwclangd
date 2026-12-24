ROOT := ../..
include $(ROOT)/common.mk

# Links the acd ELF from main.o and the sibling shared libraries. AC_DAEMON
# applies only to this directory; the shared libraries are built first by the
# root Makefile's SUBDIRS order.

.PHONY: all clean

CPPFLAGS += -DAC_DAEMON
LDFLAGS += -L../auth -lauth -L../rpc -lrpc -L../radius -lradius -L../ac -lac

# main.c initializes the libuv loop, RPC server, and session before
# entering uv_run.
TARGET := acd
SRCS := main.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
