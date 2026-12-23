ROOT := ../..
include $(ROOT)/common.mk

# Builds libauth.so from the authentication stage sources. AC_AUTH_STAGE2 is
# scoped to this directory; shared include roots come from common.mk. -fPIC is
# a non-semantic build flag kept to mirror the real product shape.

.PHONY: all clean

# -fPIC is non-semantic and kept only for build-shape realism.
CFLAGS += -fPIC
CPPFLAGS += -DAC_AUTH_STAGE2

# Objects are linked into a shared library; the rule below keeps the
# semantic flag ordering used by the real build.
TARGET := libauth.so
SRCS := auth_stage1.c auth_stage2.c auth_policy.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) -shared $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
