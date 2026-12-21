// Zod (through the ai SDK) checks once whether it may compile schemas with eval, by calling
// Function(''). The page policy has no 'unsafe-eval', so the browser refuses and logs a violation.
// Jitless mode skips the check and the eval. main.tsx imports this before anything else.
import { config } from 'zod'

config({ jitless: true })
