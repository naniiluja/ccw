import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { renderApp, useSession as seedSession } from '@/test/render'
import { server } from '@/test/server'

const stored = {
  background: 'groq/llama-3.1-8b-instant',
  think: '',
  longContext: 'acme/big-model',
  webSearch: '',
  image: '',
  longContextThreshold: 60000,
}

function mock() {
  const bodies: Record<string, string | number>[] = []
  server.use(
    http.get('*/providers', () => HttpResponse.json({ providers: [] })),
    http.get('*/accounts', () => HttpResponse.json({ accounts: [] })),
    http.get('*/api/routing', () => HttpResponse.json(stored)),
    http.post('*/api/routing', async ({ request }) => {
      bodies.push((await request.json()) as Record<string, string | number>)
      return HttpResponse.json(bodies[0])
    }),
  )
  return bodies
}

async function openTab() {
  const user = userEvent.setup()
  seedSession()
  renderApp('/providers')
  await user.click(await screen.findByRole('tab', { name: 'Định tuyến' }))
  return user
}

describe('routing tab', () => {
  it('shows the stored routing', async () => {
    mock()
    await openTab()
    expect(await screen.findByLabelText('Nền')).toHaveValue('groq/llama-3.1-8b-instant')
    expect(screen.getByLabelText('Ngữ cảnh dài')).toHaveValue('acme/big-model')
    expect(screen.getByLabelText('Suy nghĩ')).toHaveValue('')
    expect(screen.getByLabelText('Ngưỡng ngữ cảnh dài')).toHaveValue(60000)
  })

  it('sends the edited row on save', async () => {
    const bodies = mock()
    const user = await openTab()
    const think = await screen.findByLabelText('Suy nghĩ')
    await user.type(think, 'groq/deep-model')
    await user.click(screen.getByRole('button', { name: 'Lưu định tuyến' }))
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({ ...stored, think: 'groq/deep-model' })
  })

  it('shows a Vietnamese message when the server refuses', async () => {
    mock()
    server.use(
      http.post('*/api/routing', () =>
        HttpResponse.json({ error: 'think must be provider/model' }, { status: 400 }),
      ),
    )
    const user = await openTab()
    await screen.findByLabelText('Suy nghĩ')
    await user.click(screen.getByRole('button', { name: 'Lưu định tuyến' }))
    expect(
      await screen.findByText('Máy chủ từ chối cấu hình định tuyến. Kiểm tra lại từng model.'),
    ).toBeInTheDocument()
    expect(screen.queryByText(/must be provider/)).not.toBeInTheDocument()
  })

  it('refuses a bad threshold before sending', async () => {
    const bodies = mock()
    const user = await openTab()
    const t = await screen.findByLabelText('Ngưỡng ngữ cảnh dài')
    await user.clear(t)
    await user.type(t, '0')
    await user.click(screen.getByRole('button', { name: 'Lưu định tuyến' }))
    expect(await screen.findByText('Nhập số nguyên dương')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })

  it('refuses a model that is not provider/model', async () => {
    const bodies = mock()
    const user = await openTab()
    await user.type(await screen.findByLabelText('Ảnh'), 'justamodel')
    await user.click(screen.getByRole('button', { name: 'Lưu định tuyến' }))
    expect(await screen.findByText('Nhập dạng nhà-cung-cấp/model')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })
})
