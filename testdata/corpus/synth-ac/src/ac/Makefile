ROOT := ../..
include $(ROOT)/common.mk

# Builds libac.so: session state, handler dispatch hooks, and logging.
# This directory adds no semantic defines beyond common.mk; -fPIC is
# non-semantic.

.PHONY: all clean

# -fPIC is non-semantic and kept only for build-shape realism.
CFLAGS += -fPIC

# Objects are linked into a shared library; session.c exposes the
# handler dispatch entry used by the RPC server.
TARGET := libac.so
SRCS := session.c ac_log.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) -shared $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
