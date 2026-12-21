import { describe, expect, it } from 'vitest'
import { providerFailure } from './providerError'

const manage = 'https://openrouter.ai/workspaces/acme/keys/0123456789abcdef'
const tooLong = `402: ${JSON.stringify({
  message: `Prompt tokens limit exceeded: 79393 > 72382. To increase, visit ${manage} and adjust the key's monthly limit`,
  code: 402,
  metadata: { limit_source: 'openrouter_key_limit', manage_url: manage },
})}`

describe('providerFailure', () => {
  it('says a conversation is too long for what is left of the limit, and keeps the raw error as details', () => {
    const f = providerFailure(tooLong)
    expect(f).toMatchObject({ newChat: true, details: tooLong })
    expect(f?.text).toMatch(/too long for what is left/)
    expect(`${f?.text} ${f?.hint}`).not.toMatch(/https:|\{|402/)
  })

  it.each([
    ['as JSON', '402: {"message":"This request requires more credits, or fewer max_tokens.","code":402}'],
    ['with the status only in the body', '{"error":{"message":"Insufficient credits","code":402}}'],
    ['in plain words', '402 Payment Required'],
  ])('says the limit or credit is used up for any other 402, %s', (_, message) => {
    const f = providerFailure(message)
    expect(f?.text).toMatch(/spending limit or credit/)
    expect(f?.hint).toMatch(/admin/)
    expect(f?.newChat).toBeUndefined()
  })

  it.each([
    ['500: {"message":"Upstream is overloaded","code":500}', 'Upstream is overloaded'],
    ['400 {"error":{"message":"Unknown model","type":"invalid_request_error"}}', 'Unknown model'],
    ['Pi did not compact the conversation: 503: {"message":"Overloaded"}', 'Pi did not compact the conversation: Overloaded'],
  ])('takes the provider\'s own words out of %s', (message, text) => {
    expect(providerFailure(message)).toEqual({ text, details: message })
  })

  it.each([
    'The model refused: rate limit reached.',
    '429 You have reached your spending limit.',
    '{"title":"A reply is still streaming.","status":409}',
    '500: {"message":',
    '500: {"code":500}',
    '',
  ])('leaves %j alone', (message) => {
    expect(providerFailure(message)).toBeUndefined()
  })
})
