import React, { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { api, ManagedUser, UserOwnedRows, UserDeletePlan } from '../api/client'
import { ApiError } from '../api/core'
import DeleteUserDialog from './DeleteUserDialog'
import { loadFailure, type LoadFailure } from '../util/loadFailure'
import LoadError from '../components/LoadError'
import { useAuth } from '../auth/AuthContext'
import type { UserRole } from '../auth/AuthContext'
import { literalInputAttrs } from '../util/inputAttrs'
import { BELOW_SM, useMediaQuery } from '../components/useMediaQuery'
import { errorText } from '../util/errorText'
import { userLabel, userNames } from '../util/userNames'

const inputCls = 'w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm'
const btnCls = 'px-3 py-1.5 rounded text-sm font-medium transition-colors'

// The per account auto approve setting as a select value: null is "use the
// system default", true is Always, false is Never (#3900).
function autoApproveValue(v: boolean | null): 'default' | 'always' | 'never' {
  if (v === null || v === undefined) return 'default'
  return v ? 'always' : 'never'
}

function autoApproveFromValue(v: string): boolean | null {
  if (v === 'always') return true
  if (v === 'never') return false
  return null
}

export default function UsersPage() {
  const fid = useId()
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  const { isAdmin, status } = useAuth()
  const narrow = useMediaQuery(BELOW_SM)
  const [users, setUsers] = useState<ManagedUser[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [loadError, setLoadError] = useState<LoadFailure | null>(null)
  const [newUsername, setNewUsername] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [newRole, setNewRole] = useState<UserRole>('user')
  const [creating, setCreating] = useState(false)
  const [createError, setCreateError] = useState('')
  const [, setResetError] = useState<Record<number, string>>({})
  // Set when a delete came back 409 because the user owns library data. Holds
  // the user and the counts the backend reported, which drives the dialog.
  const [pendingDelete, setPendingDelete] = useState<{ user: ManagedUser; counts: UserOwnedRows } | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)

  useEffect(() => {
    document.title = `${t('nav.users', 'Users')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  // Bumped by Retry. The effect does not depend on `t`, as before, so a new
  // translation function does not refetch the list.
  const [loadAttempt, setLoadAttempt] = useState(0)
  useEffect(() => {
    if (!isAdmin) return
    setLoading(true)
    setLoadError(null)
    api.listUsers()
      .then(setUsers)
      .catch(e => setLoadError(loadFailure(e, t('users.loadFail'))))
      .finally(() => setLoading(false))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdmin, loadAttempt])

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault()
    setCreateError('')
    setCreating(true)
    try {
      const u = await api.createUser(newUsername, newPassword, newRole)
      setUsers(prev => [...prev, u])
      setNewUsername('')
      setNewPassword('')
      setNewRole('user')
    } catch (e: unknown) {
      setCreateError(e instanceof Error ? e.message : t('users.createFail'))
    } finally {
      setCreating(false)
    }
  }

  // First pass: ask the backend to delete. A user who owns nothing goes
  // straight away; one who owns library data comes back 409 with the counts,
  // and that opens the dialog rather than failing (#1899).
  async function handleDelete(u: ManagedUser) {
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('users.deleteConfirm', { username: userLabel(u) }),
      confirmLabel: t('common.delete'),
    })) return
    setError('')
    try {
      await api.deleteUser(u.id)
      setUsers(prev => prev.filter(x => x.id !== u.id))
    } catch (e: unknown) {
      if (e instanceof ApiError && e.status === 409 && e.body?.counts) {
        setPendingDelete({ user: u, counts: e.body.counts as UserOwnedRows })
        return
      }
      setError(e instanceof Error ? e.message : t('users.deleteFail'))
    }
  }

  // Second pass: the admin has chosen what happens to the library.
  async function executeDelete(u: ManagedUser, plan: UserDeletePlan) {
    setDeleteBusy(true)
    setError('')
    try {
      await api.deleteUser(u.id, plan)
      setUsers(prev => prev.filter(x => x.id !== u.id))
      setPendingDelete(null)
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : t('users.deleteFail'))
    } finally {
      setDeleteBusy(false)
    }
  }

  async function handleRoleChange(u: ManagedUser, next: UserRole) {
    if (next === u.role) return
    try {
      await api.setUserRole(u.id, next)
      setUsers(prev => prev.map(x => x.id === u.id ? { ...x, role: next } : x))
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : t('users.roleFail'))
    }
  }

  // Per-account request auto approval (#2718). Turning it on only changes what
  // happens to the account's next request; anything already queued stays.
  async function handleAutoApproveChange(u: ManagedUser, next: boolean | null) {
    try {
      const res = await api.setUserAutoApprove(u.id, next)
      setUsers(prev => prev.map(x => x.id === u.id ? {
        ...x,
        autoApproveRequests: next,
        autoApproveEffective: res?.autoApproveEffective ?? x.autoApproveEffective,
      } : x))
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : t('users.autoApproveFail'))
    }
  }

  async function handleReset(u: ManagedUser) {
    const { id } = u
    // The account goes on its own line, so the translated prompt stays as is.
    const pw = prompt(`${userLabel(u)}\n${t('users.resetPrompt', 'New password (min 8 characters):')}`)
    if (!pw) return
    try {
      await api.resetUserPassword(id, pw)
      setResetError(prev => ({ ...prev, [id]: '' }))
    } catch (e: unknown) {
      setResetError(prev => ({ ...prev, [id]: errorText(e, t('users.resetFailed', 'Failed')) }))
    }
  }

  // Shared by the table and the phone cards, so the two cannot drift apart.
  // Three roles, so a select rather than a promote/demote toggle. The server
  // refuses to demote the last admin.
  const roleSelect = (u: ManagedUser) => (
    <select
      value={u.role}
      onChange={e => void handleRoleChange(u, e.target.value as UserRole)}
      aria-label={t('users.roleFor', { username: userLabel(u) })}
      className={`px-2 py-0.5 rounded text-xs font-medium border border-slate-300 dark:border-zinc-700 ${
        u.role === 'admin'
          ? 'bg-warning-subtle text-warning-strong'
          : 'bg-slate-100 dark:bg-zinc-800 text-fg-muted'
      } pointer-coarse:min-h-11`}
    >
      <option value="admin">{t('users.roleAdmin')}</option>
      <option value="user">{t('users.roleUser')}</option>
      <option value="requester">{t('users.roleRequester')}</option>
    </select>
  )

  // The control is shown for a requester, and for any account that already has
  // a value of its own: the server honours an explicit Always or Never on any
  // role, and hiding it would hide a setting that is in force. The system
  // default, the only other source, reaches requesters alone. The value stays
  // on the account if the role changes and comes back with it.
  const hasAutoApproveControl = (u: ManagedUser) => u.role === 'requester' || u.autoApproveRequests != null
  const autoApproveToggle = (u: ManagedUser) => hasAutoApproveControl(u) && (
    <div className="flex flex-col gap-1 text-xs text-fg-muted">
      <select
        value={autoApproveValue(u.autoApproveRequests)}
        onChange={e => void handleAutoApproveChange(u, autoApproveFromValue(e.target.value))}
        aria-label={t('users.autoApproveFor', { username: userLabel(u) })}
        className="rounded border border-border bg-surface px-2 py-1 text-xs text-fg pointer-coarse:min-h-11"
      >
        {/* Use default sends null, which for an admin or user account turns
            the control into the dash, so the page could never set the value
            again. Only a requester has a default to fall back to. */}
        {u.role === 'requester' && <option value="default">{t('users.autoApproveDefault')}</option>}
        <option value="always">{t('users.autoApproveAlways')}</option>
        <option value="never">{t('users.autoApproveNever')}</option>
      </select>
      {u.autoApproveEffective !== undefined && (
        <span data-testid={`auto-approve-effective-${u.id}`}>
          {u.autoApproveEffective ? t('users.autoApproveEffectiveOn') : t('users.autoApproveEffectiveOff')}
        </span>
      )}
    </div>
  )

  // In the table an empty cell reads as missing data, so an account the
  // setting does not reach says so. The phone cards just leave it out.
  const autoApproveCell = (u: ManagedUser) => hasAutoApproveControl(u) ? autoApproveToggle(u) : (
    <span className="text-fg-muted" title={t('users.autoApproveRequestersOnly')}>
      <span aria-hidden="true">—</span>
      <span className="sr-only">{t('users.autoApproveRequestersOnly')}</span>
    </span>
  )

  // The server refuses to delete your own account or the last admin, so the
  // button says why up front instead of failing after the confirm.
  const adminCount = users.filter(x => x.role === 'admin').length
  const deleteBlockedReason = (u: ManagedUser): string | undefined => {
    if (u.username === status?.username) return t('users.deleteSelfHint')
    if (u.role === 'admin' && adminCount <= 1) return t('users.deleteLastAdminHint')
    return undefined
  }

  const actionButtons = (u: ManagedUser) => {
    const blocked = deleteBlockedReason(u)
    return (
      <>
        <button
          onClick={() => handleReset(u)}
          className={`touch-target ${btnCls} text-xs bg-slate-100 dark:bg-zinc-800 hover:bg-slate-200 dark:hover:bg-zinc-700 text-slate-700 dark:text-zinc-300 pointer-coarse:py-3.5`}
        >
          {t('users.resetPassword')}
        </button>
        <button
          onClick={() => handleDelete(u)}
          disabled={!!blocked}
          title={blocked}
          className={`touch-target ${btnCls} text-xs bg-danger-subtle hover:bg-danger-border/40 text-danger-strong pointer-coarse:py-3.5 disabled:opacity-50 disabled:cursor-not-allowed`}
        >
          {t('common.delete')}
        </button>
      </>
    )
  }

  // Shared by the table and the phone cards, like the controls above.
  const userName = (u: ManagedUser) => {
    const { primary, others } = userNames(u)
    return (
      <>
        {primary}
        {u.username === status?.username && (
          <span className="ml-2 text-xs text-fg-muted">({t('users.you')})</span>
        )}
        {others.length > 0 && (
          <span className="block text-xs font-normal text-fg-muted">{others.join(' · ')}</span>
        )}
      </>
    )
  }

  if (!isAdmin) {
    return (
      <div className="text-center py-20 text-fg-muted">
        {t('users.adminRequired', 'Admin access required.')}
      </div>
    )
  }

  return (
    <div className="space-y-8 max-w-4xl">
      {confirmDialog}
      <h1 className="text-2xl font-bold">{t('users.title')}</h1>

      {pendingDelete && (
        <DeleteUserDialog
          user={pendingDelete.user}
          counts={pendingDelete.counts}
          users={users}
          busy={deleteBusy}
          onCancel={() => setPendingDelete(null)}
          onConfirm={plan => executeDelete(pendingDelete.user, plan)}
        />
      )}

      {loading && <p className="text-sm text-fg-muted">{t('common.loading')}</p>}
      {loadError && <LoadError title={t('loadError.users', 'Could not load users')} error={loadError.message} retryable={loadError.retryable} onRetry={() => setLoadAttempt(n => n + 1)} />}
      {error && <p className="text-sm text-danger">{error}</p>}
      {/* What Auto-approve does, said as that column's note and only when a
          requester is listed: as a bare paragraph under the heading it read
          as the page's description. */}
      {!loading && !loadError && users.some(u => u.role === 'requester') && (
        <p className="text-xs text-fg-muted">
          <span className="font-medium">{t('users.colAutoApprove')}:</span> {t('users.autoApproveHint')}
        </p>
      )}

      {!loading && !loadError && narrow && (
        // Below sm each user is a card, as on History. The five column table
        // scrolled sideways there with nothing to say so, which left Reset
        // password and Delete out of sight past the right edge.
        <ul className="space-y-2" data-testid="users-cards">
          {users.map(u => (
            <li key={u.id} className="p-3 bg-white dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 rounded-lg space-y-3">
              <div className="flex items-baseline justify-between gap-3">
                <span className="font-medium min-w-0 [overflow-wrap:anywhere]">
                  {userName(u)}
                </span>
                <span className="shrink-0 text-xs text-fg-muted">
                  {new Date(u.createdAt).toLocaleDateString()}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                {roleSelect(u)}
                {autoApproveToggle(u)}
              </div>
              <div className="flex flex-wrap gap-2 justify-end">
                {actionButtons(u)}
              </div>
            </li>
          ))}
        </ul>
      )}

      {!loading && !loadError && !narrow && (
        <div className="bg-white dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 rounded-lg overflow-x-auto">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-slate-200 dark:border-zinc-800 bg-slate-50 dark:bg-zinc-950">
                <th className="px-4 py-3 text-left font-medium text-fg-muted">{t('users.colUsername')}</th>
                <th className="px-4 py-3 text-left font-medium text-fg-muted">{t('users.colRole')}</th>
                <th className="px-4 py-3 text-left font-medium text-fg-muted">{t('users.colAutoApprove')}</th>
                <th className="px-4 py-3 text-left font-medium text-fg-muted">{t('users.colCreated')}</th>
                <th className="px-4 py-3"><span className="sr-only">{t('wanted.colActions')}</span></th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-zinc-800">
              {users.map(u => (
                <tr key={u.id}>
                  <td className="px-4 py-3 font-medium">
                    {userName(u)}
                  </td>
                  <td className="px-4 py-3">
                    {roleSelect(u)}
                  </td>
                  <td className="px-4 py-3">
                    {autoApproveCell(u)}
                  </td>
                  <td className="px-4 py-3 text-fg-muted">
                    {new Date(u.createdAt).toLocaleDateString()}
                  </td>
                  <td className="px-4 py-3">
                    <div className="flex gap-2 justify-end whitespace-nowrap">
                      {actionButtons(u)}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="bg-white dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 rounded-lg p-5 max-w-2xl">
        <h2 className="text-base font-semibold mb-4">{t('users.addHeading')}</h2>
        <form onSubmit={handleCreate} className="space-y-3">
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label htmlFor={`${fid}-username`} className="block text-xs font-medium text-fg-muted mb-1">{t('users.fieldUsername')}</label>
              <input
                id={`${fid}-username`}
                {...literalInputAttrs}
                className={inputCls}
                value={newUsername}
                onChange={e => setNewUsername(e.target.value)}
                required
                autoComplete="off"
              />
            </div>
            <div>
              <label htmlFor={`${fid}-password`} className="block text-xs font-medium text-fg-muted mb-1">{t('users.fieldPassword')}</label>
              <input
                id={`${fid}-password`}
                type="password"
                className={inputCls}
                value={newPassword}
                onChange={e => setNewPassword(e.target.value)}
                required
                autoComplete="new-password"
              />
            </div>
          </div>
          <div>
            <label htmlFor={`${fid}-role`} className="block text-xs font-medium text-fg-muted mb-1">{t('users.fieldRole')}</label>
            <select
              id={`${fid}-role`}
              className={`${inputCls} pointer-coarse:min-h-11`}
              value={newRole}
              onChange={e => setNewRole(e.target.value as UserRole)}
            >
              <option value="user">{t('users.roleUser')}</option>
              <option value="admin">{t('users.roleAdmin')}</option>
              <option value="requester">{t('users.roleRequester')}</option>
            </select>
            <p className="mt-1 text-xs text-fg-muted">{t('users.roleRequesterHint')}</p>
          </div>
          {createError && <p className="text-sm text-danger">{createError}</p>}
          <button
            type="submit"
            disabled={creating || !newUsername || !newPassword}
            className={`touch-target ${btnCls} bg-slate-800 dark:bg-zinc-100 text-white dark:text-zinc-900 hover:bg-slate-700 dark:hover:bg-zinc-200 disabled:opacity-50`}
          >
            {creating ? t('common.saving') : t('users.createButton')}
          </button>
        </form>
      </div>
    </div>
  )
}
