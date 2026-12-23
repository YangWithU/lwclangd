/* basic C fixture: café */
#include <stdint.h>

#define BUFFER_SIZE 64
#define MAX(a, b) ((a) > (b) ? (a) : (b))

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

int use_widget(struct Widget *w, Point *p) {
    struct Point local;
    local.x = p->x;
    local.y = p->y;
    int (*fn)(int) = w->callback;
    if (fn != 0) {
        return fn(MAX(local.x, local.y));
    }
    for (int i = 0; i < 4; i++) {
        local.x += i;
    }
    return add(local.x, local.y);
}

#ifdef FEATURE_EXTRA
int extra_feature(void) {
    return BUFFER_SIZE;
}
#endif
