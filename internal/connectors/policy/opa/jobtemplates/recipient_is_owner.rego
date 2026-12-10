# The job rule template recipient-is-owner (Q54, Q60, Q71): mail a job
# sends or drafts with the guarded Gmail tool goes only to the job's
# owner, named in the call itself. It fails closed: anything it cannot
# read as the owner's address is denied.
#
# Parameters, in data.params: tool, the guarded tool's full call name.
package tapas.job.recipient_is_owner

# arguments is every argument each covered tool takes, as the live Gmail
# connector lists it (spec checks file, C1). policy.JobTemplates lists the
# same; a test keeps them equal.
arguments := {
	"send_message": {"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "includeSignature", "replyThreadId", "replyToMessageId", "subject", "to"},
	"reply": {"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "messageId", "replyAll", "to"},
	"forward": {"attachments", "bcc", "cc", "forwardText", "htmlBody", "includeSignature", "messageId", "to"},
	"create_draft": {"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "replyToMessageId", "subject", "to"},
	"update_draft": {"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "subject", "to"},
}

# applies holds for a call of the guarded tool.
applies if data.params.tool == concat("__", [input.where.connector, input.where.tool])

args := input.what.arguments

# METADATA
# title: Only arguments the rule knows
# description: The call passed an argument this job rule does not know for the tool, so it cannot tell where the mail goes
deny contains rego.metadata.rule() if {
	applies
	some key, _ in args
	not known(key)
}

known(key) if key in arguments[input.where.tool]

# METADATA
# title: Mail goes only to the job's owner
# description: The mail names a recipient other than the job's owner, or one Tapas could not read as the owner's address
deny contains rego.metadata.rule() if {
	applies
	some field in ["to", "cc", "bcc"]
	field in object.keys(args)
	not only_owner(args[field])
}

# METADATA
# title: The job's owner has an email address
# description: The job's owner has no verified email address Tapas can compare recipients with
deny contains rego.metadata.rule() if {
	applies
	not owner
}

# METADATA
# title: A job does not send saved drafts
# description: A saved draft goes to the draft's recipients, which the call does not name, so a job may not send one
deny contains rego.metadata.rule() if {
	applies
	input.where.tool == "send_message"
	"draftId" in object.keys(args)
}

# METADATA
# title: A reply or forward names its recipients
# description: A reply or forward with no to goes to the thread's recipients, which the call does not name, so it must name the job's owner in to
deny contains rego.metadata.rule() if {
	applies
	input.where.tool in {"reply", "forward"}
	not listed("to")
}

# METADATA
# title: A reply names its copies
# description: A reply with no cc may copy the thread's recipients, which the call does not name, so it must name the job's owner in cc
deny contains rego.metadata.rule() if {
	applies
	input.where.tool == "reply"
	not listed("cc")
}

# METADATA
# title: A job does not reply to all
# description: A reply to all goes to every recipient of the thread, which the call does not name
deny contains rego.metadata.rule() if {
	applies
	input.where.tool == "reply"
	"replyAll" in object.keys(args)
	args.replyAll != false
}

# METADATA
# title: The subject is one line
# description: The subject holds a control character, such as a line break, that could add a mail header
deny contains rego.metadata.rule() if {
	applies
	is_string(args.subject)
	regex.match(`[\x00-\x1f\x7f]`, args.subject)
}

# METADATA
# title: The subject is text
# description: The subject is not text, so Tapas cannot tell what header it would make
deny contains rego.metadata.rule() if {
	applies
	"subject" in object.keys(args)
	not is_string(args.subject)
}

# listed holds when field is a non-empty list.
listed(field) if {
	is_array(args[field])
	count(args[field]) > 0
}

# owner is the owner's address with its ASCII letters lower-cased, when it
# is a plain ASCII address. Only ASCII is folded: lower() folds Unicode, so
# the Kelvin sign would equal k, and a non-ASCII address is never taken.
owner := lower(input.who.email) if plain(input.who.email)

# only_owner holds when value is a list of strings, each a comma-separated
# list of addresses, every one the owner's.
only_owner(value) if {
	is_array(value)
	every s in value {
		is_string(s)
		every part in split(s, ",") {
			owners(part)
		}
	}
}

# owners holds when part is exactly one address, bare or as
# "Name <address>", and it is the owner's. Only ASCII spaces are trimmed
# around it: a line break, tab or other white space denies.
owners(part) if {
	a := address(part)
	plain(a)
	lower(a) == owner
}

address(part) := trim(part, " ") if not contains(part, "<")

# A display name may hold only ASCII letters, digits, space, ".", "'", "_"
# and "-": no line break, header, group, comment, quote or second address
# that a mail parser could read differently.
address(part) := trim(m[0][1], " ") if {
	contains(part, "<")
	m := regex.find_all_string_submatch_n(`^[A-Za-z0-9 ._'-]*<([^<>]*)> *$`, part, 1)
	count(m) == 1
}

# plain holds for an ASCII address: a local part and a dotted domain, no
# space, no other character.
plain(a) if {
	is_string(a)
	regex.match(`^[A-Za-z0-9._%+'-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`, a)
}
