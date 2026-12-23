#include "a/b.h"
# include <c.h> /* trailing */
#include <sys/types.h>
#include MACRO_HEADER
#include_next <next.h>
#ifdef FEATURE
#include "guarded.h"
#endif
