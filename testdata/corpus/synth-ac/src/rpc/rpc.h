#ifndef RPC_H
#define RPC_H

#include <stddef.h>
#include <stdint.h>
#include "uv.h"
#include "auth.pb-c.h"
#include "ac_types.h"

#define RPC_FRAME_MAGIC 0x41435250u
#define RPC_MAX_FRAME_LEN 65535u
#define RPC_SERVER_BACKLOG 16

typedef struct {
  uint32_t magic;
  uint32_t length;
} rpc_frame_header_t;

typedef void (*rpc_done_cb)(ac_status_t status, Auth__RadiusReply *reply, void *userdata);

int rpc_client_call(uv_loop_t *loop, const Auth__RpcRequest *request,
                    rpc_done_cb cb, void *userdata);
int rpc_server_init(uv_loop_t *loop, const char *socket_path);
int rpc_send_frame(uv_stream_t *handle, const ProtobufCMessage *message);
int rpc_read_frame(const uint8_t *data, size_t len, Auth__RpcRequest *out);

#endif
