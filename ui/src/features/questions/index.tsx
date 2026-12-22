import type { FeatureModule } from '..'
import { QuestionPage } from './QuestionPage'

// Questions show on Activity, under "Waiting on you"; each line opens its thread here. No nav entry of its own.
export const questionsFeature: FeatureModule = {
  id: 'questions',
  routes: [{ path: 'questions/:id', element: <QuestionPage /> }],
}
