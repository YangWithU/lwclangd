#include "ac_log.h"
#include <stdio.h>

static const char *ac_log_level_name(ac_log_level_t level) {
  switch (level) {
  case AC_LOG_LEVEL_INFO:
    return "INFO";
  case AC_LOG_LEVEL_WARN:
    return "WARN";
  case AC_LOG_LEVEL_ERROR:
    return "ERROR";
  default:
    return "UNKNOWN";
  }
}

static int ac_log_level_enabled(ac_log_level_t level) {
  return level >= AC_LOG_LEVEL_INFO && level <= AC_LOG_LEVEL_ERROR;
}

void ac_log_write(ac_log_level_t level, const char *msg) {
  if (!ac_log_level_enabled(level)) return;
  if (!msg) msg = "";
  fprintf(stderr, "[%s] %s\n", ac_log_level_name(level), msg);
}

static ac_log_level_t ac_log_min_level = AC_LOG_LEVEL_INFO;

void ac_log_set_min_level(ac_log_level_t level) {
  if (ac_log_level_enabled(level)) ac_log_min_level = level;
}

int ac_log_is_enabled(ac_log_level_t level) {
  return ac_log_level_enabled(level) && level >= ac_log_min_level;
}
