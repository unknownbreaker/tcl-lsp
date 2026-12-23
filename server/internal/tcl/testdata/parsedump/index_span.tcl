# A $name( index runs to its ), across spaces, newlines and ; (#174).
puts $y(a b) c
set z $q(c
)
puts $y(a;foo b) x$y(c d)z
puts $y(a $y(b c) d) $(e f) $::g(h i)
puts $y(a(b c) d ${y}(e f) a(b c)
puts [w $y(a ]b) c] d
puts $y(a #b) $y(a]b)
puts $y(a\) b) $x(a\
b) c
puts last $y(never closes
proc foo {} {}
