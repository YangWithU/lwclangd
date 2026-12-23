ROOT := ../..
include $(ROOT)/common.mk

# Builds libradius.so from the RADIUS packet and attribute codec sources.
# AC_RADIUS_V2 applies only here; -fPIC is non-semantic.

.PHONY: all clean

# -fPIC is non-semantic and kept only for build-shape realism.
CFLAGS += -fPIC
CPPFLAGS += -DAC_RADIUS_V2

# Objects are linked into a shared library; radius_attrs.c owns the
# function-pointer attribute writer table.
TARGET := libradius.so
SRCS := radius_packet.c radius_attrs.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) -shared $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
