/* basic C fixture: declarations, scopes, macros, includes */
#include <stdint.h>
#include "local.h"

#define BUFFER_SIZE 64
#define MAX(a, b) ((a) > (b) ? (a) : (b))
#define GPIO_BASE 0x40020000
#define GPIOA ((GPIO_TypeDef *) GPIO_BASE)

typedef struct Point {
    int x;
    int y;
} Point;

struct Widget {
    Point origin;
    int (*callback)(int);
};

typedef enum Color {
    COLOR_RED = 1,
    COLOR_GREEN,
    COLOR_BLUE
} Color;

static int add(int a, int b) {
    int sum = a + b;
    return sum;
}

extern const char *g_name;

int use_widget(struct Widget *w, Point *p) {
    struct Point local;
    local.x = p->x;
    local.y = p->y;
    int (*fn)(int) = w->callback;
    if (fn != 0) {
        int inner = fn(MAX(local.x, local.y));
        return inner;
    }
    for (int i = 0; i < 4; i++) {
        local.x += i;
    }
    goto done;
done:
    return add(local.x, local.y);
}

#ifdef FEATURE_EXTRA
int extra_feature(void) {
    return BUFFER_SIZE;
}
#endif
