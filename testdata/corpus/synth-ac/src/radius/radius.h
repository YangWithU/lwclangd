#ifndef RADIUS_H
#define RADIUS_H

#include <stddef.h>
#include <stdint.h>
#include "ac_types.h"
#include "auth.pb-c.h"

#define RADIUS_HEADER_LEN 20
#define RADIUS_CODE_ACCESS_ACCEPT 2
#define RADIUS_ATTR_USER_NAME 1
#define RADIUS_ATTR_SERVICE_TYPE 6
#define RADIUS_ATTR_FRAMED_IP_ADDRESS 8
#define RADIUS_ATTR_REPLY_MESSAGE 18

int radius_packet_init(radius_packet_t *pkt, uint8_t code, uint8_t id);
int radius_packet_add_attr(radius_packet_t *pkt, uint8_t type, const void *data,
                           size_t len);
int radius_packet_add_string(radius_packet_t *pkt, uint8_t type, const char *value);
int radius_packet_add_uint32(radius_packet_t *pkt, uint8_t type, uint32_t value);
int radius_build_access_accept(radius_packet_t *pkt, const Auth__RadiusReply *reply);
int radius_attr_codec_count(void);
int radius_attr_write(radius_packet_t *pkt, uint8_t type, const void *data, size_t len);

#endif
