# The job rule template argument-limits: a call of the guarded tool passes
# only arguments the tool took when the rule was approved, and every limited
# argument is present and inside its limit: equal to a value, one of a list
# of values, or the job owner's verified email address. Values are compared
# exactly, type included: no case folding, trimming or splitting. An
# argument the tool takes as a list ("list": true) must be a non-empty list
# whose every item is inside the limit; any other must be one value. It
# fails closed: anything it cannot read as inside the limits is denied.
#
# Parameters, in data.params: tool, the guarded tool's full call name;
# arguments, every argument the tool took when the rule was approved;
# limits, the limits, checked by the policy package before they get here.
package tapas.job.argument_limits

# applies holds for a call of the guarded tool.
applies if data.params.tool == concat("__", [input.where.connector, input.where.tool])

args := input.what.arguments

known := {a | some a in data.params.arguments}

# METADATA
# title: The call names its arguments
# description: The call's arguments are not an object of named arguments, so its limits cannot be checked
deny contains rego.metadata.rule() if {
	applies
	not is_object(args)
}

# METADATA
# title: Only arguments the tool took when this was approved
# description: The call passed an argument the tool did not take when this was approved, so what it does cannot be told
deny contains rego.metadata.rule() if {
	applies
	some key, _ in args
	not key in known
}

# METADATA
# title: Each limited argument is inside its limit
# description: The call left out a limited argument, or gave it a value outside its approved limit
deny contains rego.metadata.rule() if {
	applies
	some limit in data.params.limits
	not inside(limit)
}

# inside holds when the call gives the limit's argument one value inside it,
# or, for a list argument, a non-empty list of such values.
inside(limit) if {
	object.get(limit, "list", false) == false
	value := args[limit.argument]
	allowed(limit, value)
}

inside(limit) if {
	limit.list == true
	values := args[limit.argument]
	is_array(values)
	count(values) > 0
	every value in values {
		allowed(limit, value)
	}
}

# allowed holds for one string, number or boolean inside the limit.
allowed(limit, value) if {
	scalar(value)
	"equals" in object.keys(limit)
	same(value, limit.equals)
}

allowed(limit, value) if {
	scalar(value)
	some v in limit.oneOf
	same(value, v)
}

allowed(limit, value) if {
	limit.isOwner == true
	is_string(value)
	plain(input.who.email)
	value == input.who.email
}

scalar(v) if is_string(v)

scalar(v) if is_number(v)

scalar(v) if is_boolean(v)

# same holds for equal values of one type: the string "2" is not 2.
same(a, b) if {
	type_name(a) == type_name(b)
	a == b
}

# plain holds for an ASCII address: a local part and a dotted domain, no
# space, no other character.
plain(a) if {
	is_string(a)
	regex.match(`^[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`, a)
}
