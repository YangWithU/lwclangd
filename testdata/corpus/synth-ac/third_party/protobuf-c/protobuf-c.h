#ifndef PROTOBUF_C_H
#define PROTOBUF_C_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
#define PROTOBUF_C__BEGIN_DECLS extern "C" {
#define PROTOBUF_C__END_DECLS }
#else
#define PROTOBUF_C__BEGIN_DECLS
#define PROTOBUF_C__END_DECLS
#endif

#define PROTOBUF_C_VERSION_NUMBER 1005000

typedef struct ProtobufCMessage ProtobufCMessage;
typedef struct ProtobufCMessageDescriptor ProtobufCMessageDescriptor;
typedef struct ProtobufCEnumDescriptor ProtobufCEnumDescriptor;
typedef struct ProtobufCAllocator ProtobufCAllocator;

struct ProtobufCMessage {
  const ProtobufCMessageDescriptor *descriptor;
  unsigned n_unknown_fields;
  void *unknown_fields;
};

#define PROTOBUF_C_MESSAGE_INIT(descriptor) { (descriptor), 0, NULL }

size_t protobuf_c_message_get_packed_size(const ProtobufCMessage *message);
size_t protobuf_c_message_pack(const ProtobufCMessage *message, uint8_t *out);
ProtobufCMessage *protobuf_c_message_unpack(const ProtobufCMessageDescriptor *descriptor,
                                            ProtobufCAllocator *allocator,
                                            size_t len, const uint8_t *data);
void protobuf_c_message_free_unpacked(ProtobufCMessage *message,
                                      ProtobufCAllocator *allocator);

#endif
