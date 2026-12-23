#include "rpc.h"
#include <stdlib.h>
#include <string.h>

static void rpc_on_write(uv_write_t *req, int status) {
  (void)status;
  free(req);
}

int rpc_send_frame(uv_stream_t *handle, const ProtobufCMessage *message) {
  size_t body;
  uint8_t *wire;
  rpc_frame_header_t header;
  uv_buf_t buf;
  uv_write_t *req;
  if (!handle || !message) return AC_ERR_INVALID;
  body = protobuf_c_message_get_packed_size(message);
  if (body > RPC_MAX_FRAME_LEN) return AC_ERR_BUFFER;
  wire = malloc(sizeof(rpc_frame_header_t) + body);
  if (!wire) return AC_ERR_BUFFER;
  header.magic = RPC_FRAME_MAGIC;
  header.length = (uint32_t)body;
  memcpy(wire, &header, sizeof header);
  protobuf_c_message_pack(message, wire + sizeof header);
  buf = uv_buf_init((char *)wire, (unsigned)(sizeof header + body));
  req = calloc(1, sizeof *req);
  if (!req) {
    free(wire);
    return AC_ERR_BUFFER;
  }
  return uv_write(req, handle, &buf, 1, rpc_on_write) == 0 ? AC_OK : AC_ERR_RPC;
}

int rpc_read_frame(const uint8_t *data, size_t len, Auth__RpcRequest *out) {
  rpc_frame_header_t header;
  Auth__RpcRequest *parsed;
  if (!data || !out) return AC_ERR_INVALID;
  if (len < sizeof(rpc_frame_header_t)) return AC_ERR_BUFFER;
  memcpy(&header, data, sizeof header);
  if (header.magic != RPC_FRAME_MAGIC) return AC_ERR_RPC;
  if (header.length > len - sizeof header) return AC_ERR_BUFFER;
  parsed = auth__rpc_request__unpack(NULL, header.length, data + sizeof header);
  if (!parsed) return AC_ERR_RPC;
  *out = *parsed;
  auth__rpc_request__free_unpacked(parsed, NULL);
  return AC_OK;
}
