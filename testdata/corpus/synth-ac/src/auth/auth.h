#ifndef AUTH_H
#define AUTH_H

#include <stdint.h>
#include "ac_types.h"
#include "auth_result.h"

typedef enum {
  AUTH_HANDLER_LOCAL = 0,
  AUTH_HANDLER_RPC = 1
} auth_mode_t;

typedef auth_stage1_result_t (*auth_handler_fn)(ac_session_t *, const char *,
                                                const char *, auth_stage1_reply_t *);

typedef struct auth_ops {
  auth_handler_fn stage1;
  auth_handler_fn stage2;
  auth_mode_t mode;
  const char *name;
} auth_ops_t;

auth_handler_fn auth_select_handler(auth_mode_t mode);
auth_stage1_result_t auth_stage1_handle(ac_session_t *session, const char *username,
                                        const char *password, auth_stage1_reply_t *reply);
auth_stage1_result_t auth_stage2_handle(ac_session_t *session, uint32_t challenge_id,
                                        const char *response, auth_stage1_reply_t *reply);
const char *auth_local_name(void);
const char *auth_version_string(void);
const char *auth_mode_name(auth_mode_t mode);

#endif
