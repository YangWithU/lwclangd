#ifndef AC_LOG_H
#define AC_LOG_H

typedef enum {
  AC_LOG_LEVEL_INFO = 0,
  AC_LOG_LEVEL_WARN = 1,
  AC_LOG_LEVEL_ERROR = 2
} ac_log_level_t;

void ac_log_write(ac_log_level_t level, const char *msg);

#define AC_VERSION 1.0
#define AC_STR_(x) #x
#define AC_STR(x) AC_STR_(x)
#define AC_CAT_(a, b) a##b
#define AC_CAT(a, b) AC_CAT_(a, b)
#define AC_MAX_USERNAME_LEN 64
#define AC_MAX_ATTR_LEN 253
#define AC_MIN(a, b) (((a) < (b)) ? (a) : (b))
#define AC_ARRAY_SIZE(a) (sizeof(a) / sizeof((a)[0]))
#define AC_LOG_WARN(msg) ac_log_write(AC_LOG_LEVEL_WARN, (msg))
#define AC_LOG_INFO(msg) ac_log_write(AC_LOG_LEVEL_INFO, (msg))
#define AC_LOG_ERROR(msg) ac_log_write(AC_LOG_LEVEL_ERROR, (msg))

#endif
