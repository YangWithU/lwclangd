#ifndef AUTH_PB_C_H
#define AUTH_PB_C_H

#include <stddef.h>
#include <stdint.h>
#include "protobuf-c/protobuf-c.h"

PROTOBUF_C__BEGIN_DECLS

typedef enum Auth__AuthStage {
  AUTH__AUTH_STAGE__UNKNOWN = 0,
  AUTH__AUTH_STAGE__STAGE1 = 1,
  AUTH__AUTH_STAGE__STAGE2 = 2
} Auth__AuthStage;

typedef enum Auth__AuthResult {
  AUTH__AUTH_RESULT__OK = 0,
  AUTH__AUTH_RESULT__REJECT = -1,
  AUTH__AUTH_RESULT__CHALLENGE = 1
} Auth__AuthResult;

typedef struct Auth__Stage1Request Auth__Stage1Request;
typedef struct Auth__RpcRequest Auth__RpcRequest;
typedef struct Auth__RadiusReply Auth__RadiusReply;

struct Auth__Stage1Request {
  ProtobufCMessage base;
  char *username;
  char *password;
  uint32_t client_id;
};

struct Auth__RpcRequest {
  ProtobufCMessage base;
  uint32_t session_id;
  uint32_t stage;
  uint32_t challenge_id;
  char *response;
  Auth__Stage1Request *stage1;
};

struct Auth__RadiusReply {
  ProtobufCMessage base;
  uint32_t session_id;
  int32_t result;
  uint32_t radius_id;
  char *reply_message;
};

extern const ProtobufCMessageDescriptor auth__stage1_request__descriptor;
extern const ProtobufCMessageDescriptor auth__rpc_request__descriptor;
extern const ProtobufCMessageDescriptor auth__radius_reply__descriptor;
extern const ProtobufCEnumDescriptor auth__auth_stage__descriptor;
extern const ProtobufCEnumDescriptor auth__auth_result__descriptor;

static inline ProtobufCMessage auth__stage1_request__base_message(void) {
  ProtobufCMessage message = PROTOBUF_C_MESSAGE_INIT (&auth__stage1_request__descriptor);
  return message;
}

#define AUTH__STAGE1_REQUEST__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__stage1_request__descriptor), NULL, NULL, 0 }
#define AUTH__RPC_REQUEST__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__rpc_request__descriptor), 0, 0, 0, NULL, NULL }
#define AUTH__RADIUS_REPLY__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__radius_reply__descriptor), 0, 0, 0, NULL }

Auth__Stage1Request *auth__stage1_request__unpack(ProtobufCAllocator *allocator,
                                                  size_t len,
                                                  const uint8_t *data);
size_t auth__stage1_request__get_packed_size(const Auth__Stage1Request *message);
size_t auth__stage1_request__pack(const Auth__Stage1Request *message,
                                  uint8_t *out);
void auth__stage1_request__free_unpacked(Auth__Stage1Request *message,
                                         ProtobufCAllocator *allocator);

Auth__RpcRequest *auth__rpc_request__unpack(ProtobufCAllocator *allocator,
                                            size_t len, const uint8_t *data);
size_t auth__rpc_request__get_packed_size(const Auth__RpcRequest *message);
size_t auth__rpc_request__pack(const Auth__RpcRequest *message, uint8_t *out);
void auth__rpc_request__free_unpacked(Auth__RpcRequest *message,
                                      ProtobufCAllocator *allocator);

Auth__RadiusReply *auth__radius_reply__unpack(ProtobufCAllocator *allocator,
                                              size_t len,
                                              const uint8_t *data);
size_t auth__radius_reply__get_packed_size(const Auth__RadiusReply *message);
size_t auth__radius_reply__pack(const Auth__RadiusReply *message, uint8_t *out);
void auth__radius_reply__free_unpacked(Auth__RadiusReply *message,
                                       ProtobufCAllocator *allocator);

PROTOBUF_C__END_DECLS

#endif
