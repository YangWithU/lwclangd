(function_definition) @symbol.function
(declaration) @symbol.declaration
(field_declaration) @symbol.field
(type_definition) @symbol.type
(struct_specifier body: (field_declaration_list)) @symbol.record
(union_specifier body: (field_declaration_list)) @symbol.record
(enum_specifier body: (enumerator_list)) @symbol.enum
(enumerator name: (identifier) @name) @symbol.enumerator
(parameter_declaration) @symbol.parameter
(namespace_definition) @symbol.namespace
(class_specifier body: (field_declaration_list)) @symbol.class
(alias_declaration name: (type_identifier) @name) @symbol.type
