import { Link, useParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { day, FIELDS, KIND_LABEL, kindOf } from './copy'
import { useGapReport } from './queries'

/** One report the person sent, as they wrote it. */
export function ReportPage() {
  const { id = '' } = useParams()
  const report = useGapReport(id)
  const r = report.data
  return (
    <>
      <p className="small">
        <Link to="/reports">Your reports</Link>
      </p>
      {report.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(report.error)} />
        </div>
      )}
      {r && (
        <>
          <div className="section-head page-head">
            <h1 className="flush">{r.title}</h1>
          </div>
          <p className="sub">
            {KIND_LABEL[kindOf(r.kind)]}, sent {day(r.createdAt)}
          </p>
          <section className="section">
            <Card className="pad">
              <dl className="gap-fields">
                {FIELDS[kindOf(r.kind)]
                  .filter((f) => r[f.name])
                  .map((f) => (
                    <div key={f.name}>
                      <dt>{f.label}</dt>
                      <dd>{r[f.name]}</dd>
                    </div>
                  ))}
              </dl>
            </Card>
          </section>
        </>
      )}
    </>
  )
}
