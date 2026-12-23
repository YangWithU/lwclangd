# Root Makefile compiles nothing; it only recurses into subdirectories.
TOPDIR := $(CURDIR)
export TOPDIR
include common.mk
SUBDIRS = config lib apps
all:
	@$(MAKE) -C config
	$(MAKE) -C lib
	$(MAKE) -C apps
