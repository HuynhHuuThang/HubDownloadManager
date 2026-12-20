# Manual check: T23b, folding batches on the downloads page

Each batch on the downloads page can fold its files away. Finished batches start folded, running ones open, and what
you choose for a batch stays, even after a reload. Takes about 5 minutes.

## 0. Before you start

`chrome://extensions` → HubDownload → **reload**: the version reads **0.11.1**. `bin\hubdl.exe` didn't change. Start the
demo site and open <http://127.0.0.1:8765/> once (for its cookie).

## 1. The page opens tidy

Popup → **All downloads**.

**Pass:** every finished batch from earlier checks shows only its header line (title, time, its "N/N done" line and
buttons), with **▸** in front. Under the page title there are **Collapse all** and **Expand all**.

## 2. Open and close

1. Click a finished batch's **▸** (or its title). **Pass:** its files show, and the arrow turns **▾**.
2. Click it again. **Pass:** they fold away.
3. **Expand all**, then **Collapse all**. **Pass:** every batch opens, then every batch folds.

## 3. A running batch

```powershell
bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 4 --connections 2
```

**Pass:** the new batch appears **open**, with its files moving. When all 20 are done, it **folds by itself**.

Run it once more, and this time click its **▾** while it runs to fold it. **Pass:** it stays folded while it runs;
its header line and bar keep moving.

## 4. Choices stay

Open one finished batch by hand, then reload the page (F5). **Pass:** that batch is still open; the others are still
folded.

## 5. Report the results
Pass/fail for steps 1 to 4.
