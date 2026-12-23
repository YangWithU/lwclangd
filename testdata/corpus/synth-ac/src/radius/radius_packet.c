#include "radius.h"
#include "ac_log.h"
#include <arpa/inet.h>
#include <string.h>

int radius_packet_init(radius_packet_t *pkt, uint8_t code, uint8_t id) {
  if (!pkt) return AC_ERR_INVALID;
  memset(pkt, 0, sizeof *pkt);
  pkt->code = code;
  pkt->identifier = id;
  pkt->length = (uint16_t)RADIUS_HEADER_LEN;
  pkt->attributes_len = 0;
  return AC_OK;
}

int radius_packet_add_attr(radius_packet_t *pkt, uint8_t type, const void *data,
                           size_t len) {
  size_t offset;
  if (!pkt || !data) return AC_ERR_INVALID;
  if (len > AC_MAX_ATTR_LEN) return AC_ERR_BUFFER;
  offset = pkt->attributes_len;
  if (offset + 2 + len > sizeof pkt->attributes) return AC_ERR_BUFFER;
  pkt->attributes[offset] = type;
  pkt->attributes[offset + 1] = (uint8_t)(len + 2);
  memcpy(&pkt->attributes[offset + 2], data, len);
  pkt->attributes_len = offset + 2 + len;
  pkt->length = (uint16_t)(RADIUS_HEADER_LEN + pkt->attributes_len);
  return AC_OK;
}

int radius_packet_add_string(radius_packet_t *pkt, uint8_t type, const char *value) {
  size_t len;
  if (!pkt || !value) return AC_ERR_INVALID;
  len = strlen(value);
  len = AC_MIN(len, AC_MAX_ATTR_LEN);
  return radius_packet_add_attr(pkt, type, value, len);
}

int radius_packet_add_uint32(radius_packet_t *pkt, uint8_t type, uint32_t value) {
  uint32_t net = htonl(value);
  return radius_packet_add_attr(pkt, type, &net, sizeof net);
}

int radius_build_access_accept(radius_packet_t *pkt, const Auth__RadiusReply *reply) {
  int rc;
  if (!pkt || !reply) return AC_ERR_INVALID;
  rc = radius_packet_init(pkt, RADIUS_CODE_ACCESS_ACCEPT, (uint8_t)reply->radius_id);
  if (rc != AC_OK) return rc;
  if (reply->session_id != 0) {
    rc = radius_packet_add_uint32(pkt, RADIUS_ATTR_FRAMED_IP_ADDRESS, reply->session_id);
    if (rc != AC_OK) return rc;
  }
  if (reply->reply_message) {
    rc = radius_packet_add_string(pkt, RADIUS_ATTR_REPLY_MESSAGE, reply->reply_message);
    if (rc != AC_OK) return rc;
  }
  AC_LOG_INFO("radius access accept built");
  return AC_OK;
}

int radius_packet_finalize(radius_packet_t *pkt) {
  size_t total;
  if (!pkt) return AC_ERR_INVALID;
  total = RADIUS_HEADER_LEN + pkt->attributes_len;
  if (total > sizeof pkt->attributes + RADIUS_HEADER_LEN) return AC_ERR_BUFFER;
  pkt->length = (uint16_t)total;
  return AC_OK;
}

int radius_packet_validate(const radius_packet_t *pkt) {
  if (!pkt) return 0;
  if (pkt->length < RADIUS_HEADER_LEN) return 0;
  if (pkt->attributes_len > sizeof pkt->attributes) return 0;
  return pkt->length == RADIUS_HEADER_LEN + pkt->attributes_len;
}
