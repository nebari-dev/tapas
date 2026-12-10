package tapas.rules.email

# send is the Gmail tools that send mail from a person's mailbox.
send := {"send_message", "reply", "forward"}

# addressed is the Gmail tools that name a message's recipients: the ones
# that send, and the ones that write a draft send_message can send later.
# Written out, not as a union with send, so Settings can list its tools.
addressed := {"send_message", "reply", "forward", "create_draft", "update_draft"}

# arguments is every argument each addressed tool takes, as the live Gmail
# connector lists them. A job's call with any other argument is refused, so
# a name the rule does not read (a misspelling, an alias, a field added
# upstream later) cannot carry a recipient past it.
arguments := {
	"send_message": {"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "includeSignature", "replyThreadId", "replyToMessageId", "subject", "to"},
	"reply": {"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "messageId", "replyAll", "to"},
	"forward": {"attachments", "bcc", "cc", "forwardText", "htmlBody", "includeSignature", "messageId", "to"},
	"create_draft": {"attachments", "bcc", "body", "cc", "htmlBody", "includeSignature", "replyToMessageId", "subject", "to"},
	"update_draft": {"attachments", "bcc", "body", "cc", "draftId", "htmlBody", "subject", "to"},
}

# METADATA
# title: Email sends need approval
# description: An email leaves the company in the person's name, so they approve each send in the browser first.
require_approval contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in send
	not input.approval
	not input.grant
}

# A job's call has a grant in place of an approval: its owner approved the
# job's plan once, and nobody is there to approve each send. Without
# "not input.grant" above, the rule asks for approval on a job's send, and a
# job's call that asks for approval is refused. The rule below is what lets
# a job's mail through: only mail whose every recipient is the job's owner,
# and only when the call names every recipient itself.

# METADATA
# title: A job's mail goes only to its owner
# description: A job sends mail with nobody there to approve it, so it may address mail only to its owner, must name every recipient in the call, and may pass only the arguments the tool is known to take.
deny contains rego.metadata.rule() if {
	input.where.connector == "gmail"
	input.where.tool in addressed
	input.grant
	not to_owner_only
}

# to_owner_only holds when every address in to, cc and bcc is the owner's
# email as the grant copied it, no recipient comes from elsewhere, and every
# argument is one the tool is known to take.
to_owner_only if {
	input.who.email != ""
	every key, _ in input.what.arguments {
		key in arguments[input.where.tool]
	}
	every field in ["to", "cc", "bcc"] {
		only_owner(object.get(input.what.arguments, field, []))
	}
	not unnamed_recipients
}

# only_owner holds when every address is the owner's, compared without
# case. Addresses must be bare: "Alice <alice@example.com>" is not parsed,
# so it is refused.
only_owner(addresses) if {
	is_array(addresses)
	every a in addresses {
		is_string(a)
		lower(a) == lower(input.who.email)
	}
}

# unnamed_recipients holds when the mail can reach someone the call does
# not name: a sent draft goes to the draft's recipients, and a reply or a
# forward without a to (or a reply without a cc, or to all) goes to the
# thread's.
unnamed_recipients if {
	input.where.tool == "send_message"
	"draftId" in object.keys(input.what.arguments)
}

unnamed_recipients if {
	input.where.tool in {"reply", "forward"}
	empty("to")
}

unnamed_recipients if {
	input.where.tool == "reply"
	empty("cc")
}

unnamed_recipients if {
	input.where.tool == "reply"
	object.get(input.what.arguments, "replyAll", false) != false
}

empty(field) if not named(field)

named(field) if {
	addresses := input.what.arguments[field]
	is_array(addresses)
	count(addresses) > 0
}
