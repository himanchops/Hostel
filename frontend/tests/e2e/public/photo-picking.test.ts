import { test, expect, type Page } from "@playwright/test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { agreeToRules, createOwner, createTenantViaApi, loginAs } from "../helpers/api";

const BASE = "http://localhost:8080";
const RUN_ID = Date.now().toString();

test.use({ viewport: { width: 375, height: 812 } });

/**
 * A chosen file is only a pointer, and a phone's gallery can take the file
 * away before the form is sent. A real registration failed that way: "couldn't
 * reach the server", and every retry sent the same dead pointer (Dec 2026).
 */

const PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==",
  "base64",
);
const UNREADABLE = "We couldn't open this photo. Choose it again, or take a new one.";
const good = { name: "good.png", mimeType: "image/png", buffer: PNG };
const gone = { name: "gone.png", mimeType: "image/png", buffer: PNG };

/** Files called gone.* can't be read, as when the gallery took one back. */
async function breakGoneFiles(page: Page) {
  await page.addInitScript(() => {
    const real = Blob.prototype.arrayBuffer;
    Blob.prototype.arrayBuffer = function () {
      return this instanceof File && this.name.startsWith("gone")
        ? Promise.reject(new DOMException("The requested file could not be read", "NotReadableError"))
        : real.call(this);
    };
  });
}

async function fillForm(page: Page, name: string, phone: string) {
  await page.getByLabel("Full name").fill(name);
  await page.getByLabel(/^Phone number/).fill(phone);
  await page.getByLabel("Their name").fill("Test Parent");
  await page.getByLabel("Their phone").fill("9000000001");
}

const isEmpty = (el: HTMLInputElement) => el.files!.length === 0;

test("a photo deleted after it was picked still registers", async ({ page, request }) => {
  const { token, owner } = await createOwner(request, `pick-gone-${RUN_ID}`);
  const name = `Gone Photo ${RUN_ID}`;
  await page.goto(`/register/${owner.id}`);
  await fillForm(page, name, `6${RUN_ID.slice(-9)}`);

  // A real file on disk, so deleting it breaks the browser's pointer.
  const dir = mkdtempSync(join(tmpdir(), "hostel-pick-"));
  try {
    const path = join(dir, "id.png");
    writeFileSync(path, PNG);
    await page.getByLabel("Photo of the front of your ID").setInputFiles(path);
    await expect(page.getByText(/^id\.png \(/)).toBeVisible();
  } finally {
    rmSync(dir, { recursive: true });
  }
  expect(await page.getByLabel("Photo of the front of your ID").evaluate(
    (el: HTMLInputElement) => el.files![0].arrayBuffer().then(() => "readable", () => "gone"),
  )).toBe("gone");

  await page.getByRole("button", { name: "Submit registration" }).click();
  await agreeToRules(page);
  await expect(page.getByRole("heading", { name: "You're registered" })).toBeVisible();

  const pending = await request.get(`${BASE}/api/tenants?pending=true`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  const created = (await pending.json()).find((t: { name: string }) => t.name === name);
  expect((await request.get(created.id_proof_front_url)).status()).toBe(200);
});

test("a photo that can't be opened says so at its field, and can't be sent", async ({ page, request }) => {
  const { owner } = await createOwner(request, `pick-bad-${RUN_ID}`);
  await breakGoneFiles(page);
  await page.goto(`/register/${owner.id}`);
  await fillForm(page, "Bad Photo", `7${RUN_ID.slice(-9)}`);

  const front = page.getByLabel("Photo of the front of your ID");
  await front.setInputFiles(good);
  await expect(page.getByText(/^good\.png \(/)).toBeVisible();
  // A bad second choice must not leave the first one attached unseen.
  await front.setInputFiles(gone);
  await expect(page.getByText(UNREADABLE)).toBeVisible();
  expect(await front.evaluate(isEmpty)).toBe(true);
  await page.getByRole("button", { name: "Submit registration" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  await front.setInputFiles(good);
  await expect(page.getByText(UNREADABLE)).toHaveCount(0);
  await expect(page.getByText(/^good\.png \(/)).toBeVisible();
});

test("a file over 10 MB is refused when it is picked", async ({ page, request }) => {
  const { owner } = await createOwner(request, `pick-big-${RUN_ID}`);
  const says = "That file is too large. The limit is 10 MB.";
  const big = { name: "scan.pdf", mimeType: "application/pdf", buffer: Buffer.alloc(11 * 1024 * 1024) };
  await page.goto(`/register/${owner.id}`);
  const front = page.getByLabel("Photo of the front of your ID");
  await front.setInputFiles(big);
  await expect(page.getByText(says)).toBeVisible();
  expect(await front.evaluate(isEmpty)).toBe(true);
});

test("a form can't be sent while a photo is still being opened", async ({ page, request }) => {
  const { owner } = await createOwner(request, `pick-slow-${RUN_ID}`);
  await page.addInitScript(() => {
    const real = Blob.prototype.arrayBuffer;
    Blob.prototype.arrayBuffer = async function () {
      await new Promise((r) => { (window as unknown as { openIt: (v?: unknown) => void }).openIt = r; });
      return real.call(this);
    };
  });
  await page.goto(`/register/${owner.id}`);
  await fillForm(page, "Slow Photo", `8${RUN_ID.slice(-9)}`);
  await page.getByLabel("Photo of the front of your ID").setInputFiles(good);
  await expect(page.getByText("Opening…")).toBeVisible();
  await page.getByRole("button", { name: "Submit registration" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  await page.evaluate(() => (window as unknown as { openIt: () => void }).openIt());
  await expect(page.getByText(/^good\.png \(/)).toBeVisible();
  expect(await page.locator("form").evaluate((f: HTMLFormElement) => f.checkValidity())).toBe(true);
});

test("the owner's tenant forms say it too", async ({ page, request }) => {
  const { token } = await createOwner(request, `pick-owner-${RUN_ID}`);
  const tenant = await createTenantViaApi(request, token, { name: "Edit Me", phone: `9${RUN_ID.slice(-9)}` });
  await breakGoneFiles(page);
  await loginAs(page, token);

  async function checkAll() {
    for (const label of ["Photo", "ID front", "ID back"]) {
      const field = page.locator("label").filter({ hasText: new RegExp(`^${label}`) });
      await field.locator("input").setInputFiles(gone);
      await expect(field.getByText(UNREADABLE)).toBeVisible();
      expect(await field.locator("input").evaluate(isEmpty)).toBe(true);
    }
  }
  await page.goto("/tenants/new");
  await checkAll();
  await page.goto(`/tenants/${tenant.id}`);
  await page.getByRole("button", { name: /^Edit/ }).first().click();
  await checkAll();
});
