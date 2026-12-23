#ifndef AUTH_RESULT_H
#define AUTH_RESULT_H

#include <stdint.h>
#include "ac_types.h"

typedef enum {
  AUTH_STAGE1_OK = 0,
  AUTH_STAGE1_REJECT = -1,
  AUTH_STAGE1_CHALLENGE = 1,
  AUTH_STAGE1_ERROR = -2
} auth_stage1_result_t;

typedef struct {
  auth_stage1_result_t result;
  uint32_t challenge_id;
  char message[128];
} auth_stage1_reply_t;

const char *auth_result_name(auth_stage1_result_t result);

#endif
