// The extension pi loads for chat-open.mjs. pi finds its own package only for
// an import at the top of an extension's file, and the tests of that one run
// without pi.
import * as sdk from '@earendil-works/pi-coding-agent'
import open from './chat-open.mjs'

export default (pi) => open(pi, { sdk })
