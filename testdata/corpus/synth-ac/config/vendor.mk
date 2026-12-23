# AC_VENDOR_PROFILE is intentionally unset in this fixture. Static Makefile
# analysis must keep both branches (Unknown) instead of choosing one.
ifeq ($(AC_VENDOR_PROFILE),network)
CPPFLAGS += -DAC_VENDOR_NETWORK
else
CPPFLAGS += -DAC_VENDOR_DEFAULT
endif
