# Shared build settings for the synth-ac fixture. ROOT is set by the caller:
# "." in the root Makefile and "../.." in subdirectory Makefiles.
CC ?= cc
TARGET_OS ?= linux
CFLAGS ?= -O2 -g -std=gnu99 -Wall -Wextra -Wshadow
CPPFLAGS ?= -D_GNU_SOURCE
LDFLAGS ?=

# Semantic include roots: the repository root, project headers, sources, and
# generated protobuf-c headers are ordinary -I paths. third_party headers use
# -isystem so they are treated as system-style include roots.
# Only -D, -I, -isystem and -std= are semantic flags; CFLAGS/LDFLAGS keep the
# non-semantic flags for build-shape realism.
INCLUDES = -I$(ROOT) -I$(ROOT)/include -I$(ROOT)/src -I$(ROOT)/proto
SYS_INCLUDES = -isystem $(ROOT)/third_party -isystem $(ROOT)/third_party/libuv/include

ifeq ($(TARGET_OS),linux)
include $(ROOT)/config/linux.mk
endif
include $(ROOT)/config/vendor.mk
