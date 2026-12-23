#ifndef AC_TYPES_H
#define AC_TYPES_H

#include <stddef.h>
#include <stdint.h>
#include "ac_log.h"

#if defined(__linux__)
#define AC_RPC_SOCKET_PATH "/run/acd/rpc.sock"
#define AC_PLATFORM_NAME "linux"
#else
#define AC_RPC_SOCKET_PATH "/tmp/acd-rpc.sock"
#define AC_PLATFORM_NAME "generic"
#endif

#if defined(__GLIBC__)
#define AC_LIBC_NAME "glibc"
#else
#define AC_LIBC_NAME "unknown"
#endif

typedef struct ac_session ac_session_t;

typedef enum {
  AC_OK = 0,
  AC_ERR_AUTH = -1,
  AC_ERR_RPC = -2,
  AC_ERR_BUFFER = -3,
  AC_ERR_INVALID = -4
} ac_status_t;

typedef struct {
  uint8_t code;
  uint8_t identifier;
  uint16_t length;
  uint8_t authenticator[16];
  uint8_t attributes[256];
  size_t attributes_len;
} radius_packet_t;

typedef struct {
  uint8_t mac[6];
  uint32_t ip;
  uint16_t vlan;
} ac_client_info_t;

#endif
