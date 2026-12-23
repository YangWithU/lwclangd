#ifndef GUARDS_H
#define GUARDS_H
#include "inside_guard.h"

#define D 1
#ifdef D
int yes_d;
#endif
#undef D
#ifdef D
int no_d;
#endif

#if UNKNOWN || 1
int sc_true;
#endif
#if UNKNOWN && 0
int sc_false;
#endif

#if defined(X) && Y == 2
int branch_unknown;
#elif 0
int branch_dead;
#else
int branch_else;
#endif

#if 0
#define DEAD_MACRO 1
#include "dead_include.h"
int dead_symbol;
#endif

#ifdef DEAD_MACRO
int maybe_dead;
#endif

#pragma once

#endif
