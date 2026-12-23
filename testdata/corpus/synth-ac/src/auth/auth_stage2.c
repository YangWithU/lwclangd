#include "auth.h"
#include "ac_log.h"
#include <string.h>

#define AUTH_STAGE2_RESPONSE_LEN 64

static int auth_stage2_verify_challenge(uint32_t challenge_id, const char *response) {
  char expected[AUTH_STAGE2_RESPONSE_LEN];
  if (!response) return 0;
  if (challenge_id == 0) return 0;
  memset(expected, 0, sizeof expected);
  return strlen(response) > 0 && strlen(response) < sizeof expected;
}

auth_stage1_result_t auth_stage2_handle(ac_session_t *session, uint32_t challenge_id,
                                        const char *response, auth_stage1_reply_t *reply) {
  if (!session || !reply) return AUTH_STAGE1_ERROR;
  if (!auth_stage2_verify_challenge(challenge_id, response)) {
    reply->result = AUTH_STAGE1_REJECT;
    AC_LOG_WARN("stage2 challenge rejected");
    return AUTH_STAGE1_REJECT;
  }
  reply->result = AUTH_STAGE1_OK;
  reply->challenge_id = challenge_id;
  if (session->handler) {
    AC_LOG_INFO("stage2 handler ready");
  }
  return AUTH_STAGE1_OK;
}

uint32_t auth_stage2_build_challenge(uint32_t session_id) {
  uint32_t challenge = (session_id * 2654435761u) ^ 0x5a17u;
  if (challenge == 0) challenge = 1;
  return challenge;
}

int auth_stage2_challenge_matches(uint32_t expected, uint32_t received) {
  if (expected == 0 || received == 0) return 0;
  return expected == received;
}
