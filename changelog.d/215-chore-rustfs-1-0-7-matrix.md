Add RustFS `1.0.7` to the acceptance matrix and drop `1.0.2`, which falls outside
the newest five stable releases the matrix covers. The provider has no
version-specific behaviour change for `1.0.7`: the capability table's `1.0.7`
column repeats the `1.0.6` values.
