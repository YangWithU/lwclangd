(function_definition body: (compound_statement) @scope.function)
(compound_statement) @scope.block
(struct_specifier body: (field_declaration_list)) @scope.record
(union_specifier body: (field_declaration_list)) @scope.record
(enum_specifier body: (enumerator_list)) @scope.enum
(for_statement) @scope.block
(namespace_definition body: (declaration_list) @scope.namespace)
(class_specifier body: (field_declaration_list)) @scope.record
(lambda_expression) @scope.lambda
