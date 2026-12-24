# Linux target profile flags for the synth-ac fixture.
# Semantic defines only: platform identity plus the RPC/RADIUS feature gates.
# Non-semantic flags such as -O2, -g and -fPIC stay in CFLAGS.
CPPFLAGS += -D__linux__ -D__GLIBC__ -DAC_ENABLE_RPC -DAC_ENABLE_RADIUS
