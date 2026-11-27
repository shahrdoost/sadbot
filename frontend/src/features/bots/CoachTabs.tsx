import { useState } from 'react'
import {
  useGetCoachUserQuery,
  useGrantCoachCreditsMutation,
  useListCoachUsersQuery,
  type CoachMember,
  type CoachPlanEntry,
  type CoachProfile,
  type CoachUserSummary,
} from './botsApi'
import { formatDateFa, formatRial, toFaDigits } from '../../lib/utils'

const profileFields: Array<{ key: keyof CoachProfile; label: string; suffix?: string }> = [
  { key: 'gender', label: 'جنسیت' },
  { key: 'age', label: 'سن', suffix: 'سال' },
  { key: 'height', label: 'قد', suffix: 'cm' },
  { key: 'weight', label: 'وزن', suffix: 'kg' },
  { key: 'goal', label: 'هدف' },
  { key: 'activity', label: 'سطح فعالیت' },
  { key: 'days', label: 'روزهای تمرین', suffix: 'روز' },
  { key: 'equipment', label: 'تجهیزات' },
  { key: 'sport', label: 'ورزش' },
  { key: 'level', label: 'سطح' },
  { key: 'health', label: 'وضعیت سلامت' },
]

function profileValue(p: CoachProfile, key: keyof CoachProfile): string {
  const v = p[key]
  if (v == null || v === '') return '—'
  return toFaDigits(String(v))
}

function planKindLabel(kind?: string): string {
  return kind === 'revision' ? 'اصلاح' : 'برنامهٔ جدید'
}

function PlatformBadge({ platform }: { platform: string }) {
  if (platform === 'kat') {
    return <span className="inline-block text-xs rounded-full bg-violet-100 dark:bg-violet-900 text-violet-700 dark:text-violet-300 px-2 py-0.5">کت</span>
  }
  return <span className="inline-block text-xs rounded-full bg-sky-100 dark:bg-sky-900 text-sky-700 dark:text-sky-300 px-2 py-0.5">تلگرام</span>
}

// CoachUsersTab is the coach template's users view: one row per user with the
// profile they filled, the plans/revisions they received and their quota.
export function CoachUsersTab({ botId }: { botId: string }) {
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [detailFor, setDetailFor] = useState<number | null>(null)
  const { data } = useListCoachUsersQuery({ botId, q, page })
  const total = data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / 20))

  return (
    <div className="card">
      <div className="p-4 border-b border-slate-200 dark:border-slate-700 flex flex-wrap items-center gap-3">
        <input
          className="input max-w-sm"
          placeholder="جستجو: username، نام یا telegram_id…"
          value={q}
          onChange={(e) => { setQ(e.target.value); setPage(1) }}
        />
        <span className="text-sm text-slate-500 dark:text-slate-400">
          {toFaDigits(total)} کاربر
        </span>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead className="bg-slate-50 dark:bg-slate-900 text-slate-500 dark:text-slate-400">
            <tr>
              <th className="text-start px-4 py-3">ID تلگرام</th>
              <th className="text-start px-4 py-3">پلتفرم</th>
              <th className="text-start px-4 py-3">نام</th>
              <th className="text-start px-4 py-3">پروفایل</th>
              <th className="text-start px-4 py-3">برنامه‌ها</th>
              <th className="text-start px-4 py-3">اصلاحات</th>
              <th className="text-start px-4 py-3">برنامهٔ فعلی</th>
              <th className="text-start px-4 py-3">سهمیه</th>
              <th className="text-start px-4 py-3">آخرین برنامه</th>
              <th className="text-start px-4 py-3"></th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
            {data?.users.map((u) => (
              <CoachUserRow key={u.user_id} u={u} onOpen={() => setDetailFor(u.user_id)} />
            ))}
            {data && data.users.length === 0 && (
              <tr><td colSpan={10} className="p-8 text-center text-slate-400 dark:text-slate-500">کاربری یافت نشد</td></tr>
            )}
          </tbody>
        </table>
      </div>
      {pages > 1 && (
        <div className="flex items-center justify-between px-4 py-3 border-t border-slate-200 dark:border-slate-700 text-sm">
          <button className="btn-secondary py-1" disabled={page <= 1} onClick={() => setPage(page - 1)}>قبلی</button>
          <span className="text-slate-500 dark:text-slate-400">صفحهٔ {toFaDigits(page)} از {toFaDigits(pages)}</span>
          <button className="btn-secondary py-1" disabled={page >= pages} onClick={() => setPage(page + 1)}>بعدی</button>
        </div>
      )}
      {detailFor != null && (
        <CoachUserDrawer botId={botId} userId={detailFor} onClose={() => setDetailFor(null)} />
      )}
    </div>
  )
}

function CoachUserRow({ u, onOpen }: { u: CoachUserSummary; onOpen: () => void }) {
  const hasProfile = Boolean(u.profile && u.profile.gender && u.profile.age)
  return (
    <tr className="hover:bg-slate-50 dark:hover:bg-slate-800">
      <td className="px-4 py-2 font-mono text-xs" dir="ltr">{u.telegram_id}</td>
      <td className="px-4 py-2"><PlatformBadge platform={u.platform} /></td>
      <td className="px-4 py-2">
        {u.first_name ?? '—'}
        {u.username && (
          <span className="ms-1 font-mono text-xs text-slate-400" dir="ltr">@{u.username}</span>
        )}
        {u.is_blocked && <span className="ms-1 text-xs text-red-500" title="ربات را بلاک کرده">🚫</span>}
      </td>
      <td className="px-4 py-2 whitespace-nowrap">
        {hasProfile ? (
          <span className="text-slate-600 dark:text-slate-300">
            {u.profile.gender} · {toFaDigits(u.profile.age ?? '—')} سال · {toFaDigits(u.profile.weight ?? '—')} kg
          </span>
        ) : (
          <span className="text-amber-600 dark:text-amber-400">ناقص</span>
        )}
        {u.member_count > 1 && (
          <div className="text-xs text-brand-600 dark:text-brand-400">
            👥 {toFaDigits(u.member_count)} نفر{u.active_member ? ` · ${u.active_member} فعال` : ''}
          </div>
        )}
      </td>
      <td className="px-4 py-2">{toFaDigits(u.plan_count)}</td>
      <td className="px-4 py-2">{toFaDigits(u.revision_count)}</td>
      <td className="px-4 py-2">
        {u.has_plan ? (
          <span className="text-green-600 dark:text-green-400">دارد</span>
        ) : (
          <span className="text-slate-400">—</span>
        )}
        {u.plan_credits > 0 && (
          <span className="ms-1 text-xs text-brand-600 dark:text-brand-400">+{toFaDigits(u.plan_credits)}</span>
        )}
      </td>
      <td className="px-4 py-2 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
        رایگان {toFaDigits(u.free_plans_used)}/{toFaDigits(u.free_plan_limit)}
        <br />
        اصلاح {toFaDigits(u.revisions_used)}/{toFaDigits(u.revision_limit)}
      </td>
      <td className="px-4 py-2 whitespace-nowrap text-slate-500 dark:text-slate-400">
        {u.last_plan_at ? formatDateFa(u.last_plan_at) : '—'}
        {u.last_plan_at && (
          <div className="text-xs">{planKindLabel(u.last_plan_kind)}</div>
        )}
      </td>
      <td className="px-4 py-2">
        <button className="btn-ghost text-xs" onClick={onOpen}>جزئیات</button>
      </td>
    </tr>
  )
}

// CollapsiblePlan renders a long plan text behind <details>.
function CollapsiblePlan({ title, text, meta }: { title: string; text: string; meta?: React.ReactNode }) {
  return (
    <details className="rounded-lg border border-slate-200 dark:border-slate-700 p-3">
      <summary className="cursor-pointer text-sm font-semibold">
        {title}
        {meta}
      </summary>
      <pre className="mt-2 whitespace-pre-wrap break-words text-xs leading-6 text-slate-700 dark:text-slate-300">
        {text || '—'}
      </pre>
    </details>
  )
}

function memberStatusLabel(m: CoachMember): string {
  if (m.status === 'plan') return '✅ برنامه دارد'
  if (m.status === 'ready') return '📝 پروفایل کامل، بدون برنامه'
  return '🕐 پروفایل ناقص'
}

// CoachMembersCard lists every person the user manages. Each row opens to that
// person's profile, plan and history, so the panel mirrors the bot's
// «👥 افراد» screen instead of only showing the active member.
function CoachMembersCard({ members }: { members: CoachMember[] }) {
  if (members.length <= 1) return null
  return (
    <div className="card p-4 space-y-2">
      <div className="text-sm font-semibold">
        👥 افراد تحت مدیریت ({toFaDigits(members.length)})
      </div>
      {members.map((m) => (
        <details key={m.id} className="rounded-lg border border-slate-200 dark:border-slate-700 p-3">
          <summary className="cursor-pointer text-sm font-semibold flex flex-wrap items-center gap-2">
            <span>{m.active ? '✅' : '👤'} {m.name || '—'}</span>
            {m.active && (
              <span className="text-xs rounded-full bg-brand-100 dark:bg-brand-900 text-brand-700 dark:text-brand-300 px-2 py-0.5">
                فعال
              </span>
            )}
            <span className="text-xs font-normal text-slate-500 dark:text-slate-400">{memberStatusLabel(m)}</span>
            <span className="text-xs font-normal text-slate-400">
              {toFaDigits(m.plan_count)} برنامه · {toFaDigits(m.revision_count)} اصلاح
              {m.last_plan_at ? ` · آخرین: ${formatDateFa(m.last_plan_at)}` : ''}
            </span>
          </summary>

          <div className="mt-3 space-y-3">
            <div className="grid grid-cols-2 sm:grid-cols-3 gap-2 text-sm">
              {profileFields.map((f) => (
                <div key={f.key} className="rounded-lg bg-slate-50 dark:bg-slate-800 p-2">
                  <div className="text-xs text-slate-400">{f.label}</div>
                  <div className="text-slate-700 dark:text-slate-200">
                    {profileValue(m.profile, f.key)}{' '}
                    {m.profile?.[f.key] != null && f.suffix
                      ? <span className="text-xs text-slate-400">{f.suffix}</span>
                      : null}
                  </div>
                </div>
              ))}
            </div>

            <div className="text-xs text-slate-500 dark:text-slate-400">
              اصلاحات این برنامه: {toFaDigits(m.revisions_used)} از {toFaDigits(m.revision_limit)}
              {' · '}فایل‌های تحلیل‌شده: {toFaDigits(m.prev_program_count)}
            </div>

            <div className="space-y-2">
              <div className="text-xs font-semibold text-slate-500 dark:text-slate-400">📋 برنامهٔ فعلی</div>
              {m.current_plan ? (
                <CollapsiblePlan title="متن برنامه" text={m.current_plan} />
              ) : (
                <div className="text-sm text-slate-400">هنوز برنامه‌ای ساخته نشده.</div>
              )}
            </div>

            {m.previous_programs.length > 0 && (
              <div className="space-y-2">
                <div className="text-xs font-semibold text-slate-500 dark:text-slate-400">
                  🗂 برنامه‌های قبلی ({toFaDigits(m.previous_programs.length)})
                </div>
                {m.previous_programs.map((p, i) => (
                  <CollapsiblePlan
                    key={i}
                    title={p.name || `فایل ${toFaDigits(i + 1)}`}
                    meta={p.at ? <span className="ms-2 text-xs text-slate-400">{formatDateFa(p.at)}</span> : null}
                    text={p.summary}
                  />
                ))}
              </div>
            )}

            {m.plan_history.length > 0 && (
              <div className="space-y-2">
                <div className="text-xs font-semibold text-slate-500 dark:text-slate-400">
                  🕘 تاریخچهٔ برنامه‌ها ({toFaDigits(m.plan_history.length)})
                </div>
                {m.plan_history.map((e, i) => (
                  <CollapsiblePlan
                    key={i}
                    title={planKindLabel(e.kind)}
                    meta={
                      <span className="ms-2 text-xs text-slate-400">
                        {e.at ? formatDateFa(e.at) : ''}
                        {e.note ? ` — ${e.note}` : ''}
                      </span>
                    }
                    text={e.plan}
                  />
                ))}
              </div>
            )}
          </div>
        </details>
      ))}
    </div>
  )
}

function CoachUserDrawer({ botId, userId, onClose }: { botId: string; userId: number; onClose: () => void }) {
  const { data: d, isLoading } = useGetCoachUserQuery({ botId, userId })
  const [grant, { isLoading: granting }] = useGrantCoachCreditsMutation()
  const [note, setNote] = useState<string | null>(null)

  const onGrant = async (kind: 'plan' | 'revisions', n: number) => {
    setNote(null)
    try {
      await grant({ botId, userId, kind, n }).unwrap()
      setNote(kind === 'plan' ? '✅ یک برنامهٔ جدید اضافه شد.' : '✅ بستهٔ اصلاح اضافه شد.')
    } catch {
      setNote('❌ عملیات ناموفق بود')
    }
  }

  return (
    <div className="fixed inset-0 bg-black/30 flex justify-end z-50" onClick={onClose}>
      <div
        className="bg-white dark:bg-slate-900 w-full sm:max-w-2xl h-full overflow-y-auto shadow-xl p-5 space-y-4"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <h3 className="font-bold">پنل کاربر مربی</h3>
          <button className="btn-ghost" onClick={onClose}>بستن</button>
        </div>

        {isLoading || !d ? (
          <div className="text-slate-500 dark:text-slate-400">در حال بارگذاری…</div>
        ) : (
          <>
            <div className="card p-4 text-sm space-y-1">
              <div className="flex items-center gap-2 flex-wrap">
                <span className="font-semibold">{d.first_name ?? '—'}</span>
                {d.username && <span className="font-mono text-xs text-slate-500" dir="ltr">@{d.username}</span>}
                <PlatformBadge platform={d.platform} />
                {d.is_blocked && <span className="text-xs text-red-600">🚫 بلاک‌شده</span>}
              </div>
              <div className="font-mono text-xs text-slate-500 dark:text-slate-400" dir="ltr">{d.telegram_id}</div>
              <div className="flex flex-wrap gap-3 text-slate-500 dark:text-slate-400">
                <span>اولین ورود: {formatDateFa(d.first_seen_at)}</span>
                <span>آخرین فعالیت: {formatDateFa(d.last_seen_at)}</span>
                {d.step && <span>مرحله: {d.step}</span>}
              </div>
            </div>

            <CoachMembersCard members={d.members ?? []} />

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">📝 پروفایل</div>
              <div className="grid grid-cols-2 sm:grid-cols-3 gap-2 text-sm">
                {profileFields.map((f) => (
                  <div key={f.key} className="rounded-lg bg-slate-50 dark:bg-slate-800 p-2">
                    <div className="text-xs text-slate-400">{f.label}</div>
                    <div className="text-slate-700 dark:text-slate-200">
                      {profileValue(d.profile, f.key)}{' '}
                      {d.profile?.[f.key] != null && f.suffix ? <span className="text-xs text-slate-400">{f.suffix}</span> : null}
                    </div>
                  </div>
                ))}
              </div>
            </div>

            <div className="card p-4 space-y-3">
              <div className="text-sm font-semibold">🎁 سهمیه و پرداخت</div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-sm">
                <div className="rounded-lg bg-slate-50 dark:bg-slate-800 p-3 space-y-1">
                  <div>برنامه‌های رایگان: {toFaDigits(d.free_plans_used)} از {toFaDigits(d.free_plan_limit)}</div>
                  <div>برنامه‌های خریداری‌شده: {toFaDigits(d.plan_credits)}</div>
                  <div>کل برنامه‌های ساخته‌شده: {toFaDigits(d.plan_count)}</div>
                </div>
                <div className="rounded-lg bg-slate-50 dark:bg-slate-800 p-3 space-y-1">
                  <div>اصلاحات این برنامه: {toFaDigits(d.revisions_used)} از {toFaDigits(d.revision_limit)}</div>
                  <div>بستهٔ اصلاح خریداری‌شده: {toFaDigits(d.revision_credits)}</div>
                  <div>کل اصلاحات: {toFaDigits(d.revision_count)}</div>
                </div>
              </div>
              <div className="flex flex-wrap gap-2">
                <button className="btn-ghost" disabled={granting} onClick={() => onGrant('plan', 1)}>
                  +۱ برنامه
                </button>
                <button className="btn-ghost" disabled={granting} onClick={() => onGrant('revisions', 10)}>
                  +۱۰ اصلاح
                </button>
              </div>
              {note && <div className="text-sm text-slate-600 dark:text-slate-300">{note}</div>}
            </div>

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">📋 برنامهٔ فعلی</div>
              {d.current_plan ? (
                <CollapsiblePlan title="متن برنامه" text={d.current_plan} />
              ) : (
                <div className="text-sm text-slate-400">هنوز برنامه‌ای ساخته نشده.</div>
              )}
            </div>

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">🗂 برنامه‌های قبلی که کاربر فرستاده ({toFaDigits(d.previous_programs.length)})</div>
              {d.previous_programs.length === 0 && (
                <div className="text-sm text-slate-400">فایلی ارسال نکرده.</div>
              )}
              {d.previous_programs.map((p, i) => (
                <CollapsiblePlan
                  key={i}
                  title={p.name || `فایل ${toFaDigits(i + 1)}`}
                  meta={p.at ? <span className="ms-2 text-xs text-slate-400">{formatDateFa(p.at)}</span> : null}
                  text={p.summary}
                />
              ))}
            </div>

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">🕘 تاریخچهٔ برنامه‌ها ({toFaDigits(d.plan_history.length)})</div>
              {d.plan_history.length === 0 && (
                <div className="text-sm text-slate-400">تاریخچه‌ای ثبت نشده.</div>
              )}
              {d.plan_history.map((e: CoachPlanEntry, i) => (
                <CollapsiblePlan
                  key={i}
                  title={`${planKindLabel(e.kind)}`}
                  meta={
                    <span className="ms-2 text-xs text-slate-400">
                      {e.at ? formatDateFa(e.at) : ''}
                      {e.note ? ` — ${e.note}` : ''}
                    </span>
                  }
                  text={e.plan}
                />
              ))}
            </div>

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">💰 پرداخت‌ها ({toFaDigits(d.payments.length)})</div>
              {d.payments.length === 0 && <div className="text-sm text-slate-400">پرداختی ندارد.</div>}
              {d.payments.length > 0 && (
                <table className="w-full text-xs">
                  <thead className="text-slate-400">
                    <tr>
                      <th className="text-start py-1">تاریخ</th>
                      <th className="text-start py-1">نوع</th>
                      <th className="text-start py-1">مبلغ</th>
                      <th className="text-start py-1">وضعیت</th>
                    </tr>
                  </thead>
                  <tbody>
                    {d.payments.map((p) => (
                      <tr key={p.id} className="border-t border-slate-100 dark:border-slate-800">
                        <td className="py-1 whitespace-nowrap">{formatDateFa(p.created_at)}</td>
                        <td className="py-1">
                          {p.kind === 'coach_plan' ? 'برنامه' : p.kind === 'coach_revisions' ? 'بستهٔ اصلاح' : p.kind}
                        </td>
                        <td className="py-1 whitespace-nowrap">{formatRial(p.amount_rials)}</td>
                        <td className="py-1">{p.status}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>

            <div className="card p-4 space-y-2">
              <div className="text-sm font-semibold">📈 فعالیت اخیر ({toFaDigits(d.events.length)})</div>
              {d.events.length === 0 && <div className="text-sm text-slate-400">رخدادی ثبت نشده.</div>}
              <ul className="text-xs space-y-1 text-slate-600 dark:text-slate-300">
                {d.events.map((e) => (
                  <li key={e.id} className="flex gap-2">
                    <span className="text-slate-400 whitespace-nowrap">{formatDateFa(e.created_at)}</span>
                    <span className="font-mono" dir="ltr">{e.kind}</span>
                    {e.text && <span className="truncate">{e.text}</span>}
                  </li>
                ))}
              </ul>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
