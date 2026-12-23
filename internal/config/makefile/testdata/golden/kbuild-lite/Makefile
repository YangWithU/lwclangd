ARCH = $(shell uname -m)
obj-y = main.o
obj-y: CFLAGS += -DOBJ_FLAG
EXTRA_CFLAGS = -Iarch/$(ARCH)/inc -DKBUILD_DEF -Iarch/inc
all: vmlinux
