#ifndef DUAL_H
#define DUAL_H
namespace api {
class Handler {
public:
    int run(int value);
private:
    int state_;
};
}
#endif
