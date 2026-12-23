(preproc_def name: (identifier) @name value: (preproc_arg) @value) @item.macro.object
(preproc_function_def name: (identifier) @name value: (preproc_arg) @value) @item.macro.function
(preproc_ifdef name: (identifier) @name) @preproc.ifdef
(preproc_if) @preproc.if
(preproc_elif) @preproc.elif
(preproc_else) @preproc.else
(preproc_include path: (_) @path) @include
