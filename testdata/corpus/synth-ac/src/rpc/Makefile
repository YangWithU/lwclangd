ROOT := ../..
include $(ROOT)/common.mk

# Builds librpc.so: unixsocket client/server, frame codec, and the two-stage
# RPC dispatch path. This directory adds no semantic defines beyond common.mk;
# -fPIC is non-semantic.

.PHONY: all clean

# -fPIC is non-semantic and kept only for build-shape realism.
CFLAGS += -fPIC

# Objects are linked into a shared library; rpc_frame.c carries the
# protobuf-c frame codec helpers.
TARGET := librpc.so
SRCS := rpc_client.c rpc_server.c rpc_frame.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) -shared $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
