#include "radius.h"
#include "ac_log.h"
#include <string.h>

typedef int (*radius_attr_writer_fn)(radius_packet_t *, uint8_t, const void *, size_t);
typedef struct {
  uint8_t type;
  radius_attr_writer_fn write;
} radius_attr_codec_t;

static int radius_write_string(radius_packet_t *pkt, uint8_t type, const void *data,
                               size_t len) {
  (void)len;
  return radius_packet_add_string(pkt, type, (const char *)data);
}

static int radius_write_uint32(radius_packet_t *pkt, uint8_t type, const void *data,
                               size_t len) {
  uint32_t value;
  if (!data || len < sizeof value) return AC_ERR_INVALID;
  memcpy(&value, data, sizeof value);
  return radius_packet_add_uint32(pkt, type, value);
}

static const radius_attr_codec_t radius_writers[] = {
  { RADIUS_ATTR_USER_NAME, radius_write_string },
  { RADIUS_ATTR_REPLY_MESSAGE, radius_write_string },
  { RADIUS_ATTR_FRAMED_IP_ADDRESS, radius_write_uint32 },
};

int radius_attr_codec_count(void) {
  return (int)AC_ARRAY_SIZE(radius_writers);
}

int radius_attr_write(radius_packet_t *pkt, uint8_t type, const void *data, size_t len) {
  int i;
  for (i = 0; i < radius_attr_codec_count(); i++) {
    if (radius_writers[i].type == type && radius_writers[i].write) {
      return radius_writers[i].write(pkt, type, data, len);
    }
  }
  AC_LOG_WARN("unsupported radius attribute");
  return AC_ERR_INVALID;
}
