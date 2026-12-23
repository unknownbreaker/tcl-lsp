# Suppression comments: `# tcl-lsp: ignore <check-id>` on the line directly
# above a command silences that one Check on that command only.

# tcl-lsp: ignore self-assignment
set a $a

# A different Check stays on.
# tcl-lsp: ignore self-comparison
set b $b

# The command after next stays on.
# tcl-lsp: ignore self-assignment
set c 1
set c $c

# tcl-lsp: ignore self-assignment

set d $d

# tcl-lsp: ignore bogus-check
set e $e

proc p {x} {
    # tcl-lsp: ignore self-comparison
    if {$x eq $x} {
        # tcl-lsp: ignore self-assignment
        set y $y
    }
    set y $y
    return
    # tcl-lsp: ignore unreachable-code
    puts dead
}
