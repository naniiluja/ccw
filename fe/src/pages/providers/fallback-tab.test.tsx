import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { renderApp, useSession as seedSession } from '@/test/render'
import { server } from '@/test/server'

const stored = { 'gpt-5': ['groq/a', 'acme/b'] }

function mock() {
  const bodies: Record<string, string[]>[] = []
  server.use(
    http.get('*/providers', () => HttpResponse.json({ providers: [] })),
    http.get('*/accounts', () => HttpResponse.json({ accounts: [] })),
    http.get('*/api/fallback', () => HttpResponse.json(stored)),
    http.post('*/api/fallback', async ({ request }) => {
      bodies.push((await request.json()) as Record<string, string[]>)
      return HttpResponse.json(bodies[0])
    }),
  )
  return bodies
}

async function openTab() {
  const user = userEvent.setup()
  seedSession()
  renderApp('/providers')
  await user.click(await screen.findByRole('tab', { name: 'Fallback' }))
  return user
}

const save = () => screen.getByRole('button', { name: 'Lưu fallback' })

describe('fallback tab', () => {
  it('shows the stored chain in order', async () => {
    mock()
    await openTab()
    const row = await screen.findByRole('group', { name: 'gpt-5' })
    const items = within(row).getAllByRole('listitem')
    expect(items.map((i) => i.textContent)).toEqual([
      expect.stringContaining('groq/a'),
      expect.stringContaining('acme/b'),
    ])
  })

  it('adds, reorders and removes targets and sends the order', async () => {
    const bodies = mock()
    const user = await openTab()
    const row = await screen.findByRole('group', { name: 'gpt-5' })
    await user.type(within(row).getByLabelText('Đích mới'), 'x/c')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    await user.click(within(row).getByRole('button', { name: 'Đưa acme/b lên' }))
    await user.click(within(row).getByRole('button', { name: 'Xóa groq/a' }))
    await user.click(save())
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({ 'gpt-5': ['acme/b', 'x/c'] })
  })

  it('adds a new source model', async () => {
    const bodies = mock()
    const user = await openTab()
    await user.type(await screen.findByLabelText('Model nguồn'), 'claude-x')
    await user.click(screen.getByRole('button', { name: 'Thêm model' }))
    const row = await screen.findByRole('group', { name: 'claude-x' })
    await user.type(within(row).getByLabelText('Đích mới'), 'y/z')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    await user.click(save())
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({ ...stored, 'claude-x': ['y/z'] })
  })

  it('refuses a self reference and a duplicate', async () => {
    const bodies = mock()
    const user = await openTab()
    await user.type(await screen.findByLabelText('Model nguồn'), 'p/self')
    await user.click(screen.getByRole('button', { name: 'Thêm model' }))
    const selfRow = await screen.findByRole('group', { name: 'p/self' })
    await user.type(within(selfRow).getByLabelText('Đích mới'), 'p/self')
    await user.click(within(selfRow).getByRole('button', { name: 'Thêm đích' }))
    expect(
      await within(selfRow).findByText('Đích không được trỏ về chính model nguồn'),
    ).toBeInTheDocument()
    const row = screen.getByRole('group', { name: 'gpt-5' })
    const input = within(row).getByLabelText('Đích mới')
    await user.type(input, 'groq/a')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    expect(await within(row).findByText('Đích này đã có trong chuỗi')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })

  it('refuses a sixth target and a target that is not provider/model', async () => {
    mock()
    const user = await openTab()
    const row = await screen.findByRole('group', { name: 'gpt-5' })
    const input = within(row).getByLabelText('Đích mới')
    await user.type(input, 'nomodel')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    expect(await within(row).findByText('Nhập dạng nhà-cung-cấp/model')).toBeInTheDocument()
    for (const t of ['p/1', 'p/2', 'p/3']) {
      await user.clear(input)
      await user.type(input, t)
      await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    }
    await user.clear(input)
    await user.type(input, 'p/6')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    expect(await within(row).findByText('Mỗi chuỗi tối đa 5 đích')).toBeInTheDocument()
  })

  it('refuses a loop between two models', async () => {
    const bodies = mock()
    server.use(http.get('*/api/fallback', () => HttpResponse.json({ 'a/m': ['b/n'] })))
    const user = await openTab()
    await user.type(await screen.findByLabelText('Model nguồn'), 'b/n')
    await user.click(screen.getByRole('button', { name: 'Thêm model' }))
    const row = await screen.findByRole('group', { name: 'b/n' })
    await user.type(within(row).getByLabelText('Đích mới'), 'a/m')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    expect(await within(row).findByText('Chuỗi fallback tạo thành vòng lặp')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })

  it('shows a Vietnamese message when the server refuses', async () => {
    mock()
    server.use(
      http.post('*/api/fallback', () =>
        HttpResponse.json({ error: 'unknown provider zzz' }, { status: 400 }),
      ),
    )
    const user = await openTab()
    await screen.findByRole('group', { name: 'gpt-5' })
    await user.click(save())
    expect(
      await screen.findByText('Máy chủ từ chối cấu hình fallback. Kiểm tra lại từng model.'),
    ).toBeInTheDocument()
    expect(screen.queryByText(/unknown provider/)).not.toBeInTheDocument()
  })

  it('adds a target when the stored config already holds a mutual pair', async () => {
    const bodies = mock()
    server.use(
      http.get('*/api/fallback', () =>
        HttpResponse.json({ 'groq/a': ['groq/b'], 'groq/b': ['groq/a'] }),
      ),
    )
    const user = await openTab()
    await user.type(await screen.findByLabelText('Model nguồn'), 'gpt-5')
    await user.click(screen.getByRole('button', { name: 'Thêm model' }))
    const row = await screen.findByRole('group', { name: 'gpt-5' })
    await user.type(within(row).getByLabelText('Đích mới'), 'cerebras/x')
    await user.click(within(row).getByRole('button', { name: 'Thêm đích' }))
    expect(within(row).queryByText('Chuỗi fallback tạo thành vòng lặp')).not.toBeInTheDocument()
    await user.click(save())
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]['gpt-5']).toEqual(['cerebras/x'])
  })
})
