# synth-ac fixture root Makefile.
# This Makefile compiles nothing; it only recurses into subdirectory Makefiles
# through SUBDIRS. Object compilation and linking live in each src/*/Makefile.
ROOT := .
include $(ROOT)/common.mk

SUBDIRS := src/auth src/rpc src/radius src/ac src/main

.PHONY: all clean
all:
	@for d in $(SUBDIRS); do $(MAKE) -C $$d || exit 1; done
clean:
	@for d in $(SUBDIRS); do $(MAKE) -C $$d clean; done
