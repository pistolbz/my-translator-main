package com.mytranslator.app

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.media.projection.MediaProjectionConfig
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.Spannable
import android.text.SpannableString
import android.text.style.ForegroundColorSpan
import android.util.TypedValue
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import android.widget.AdapterView
import android.widget.ArrayAdapter
import android.widget.Button
import android.widget.EditText
import android.widget.RadioButton
import android.widget.Spinner
import android.widget.TextView
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView

private const val REQUEST_PERMISSIONS = 1
private const val REQUEST_PROJECTION = 2
private const val REFRESH_MILLIS = 100L // redraw at most this often, however fast tokens arrive
private const val SCROLL_TO_END = 1_000_000

private val LANGUAGES = linkedMapOf(
    "Tiếng Anh" to "en",
    "Tiếng Việt" to "vi",
    "Tiếng Trung" to "zh",
    "Tiếng Nhật" to "ja",
    "Tiếng Hàn" to "ko",
    "Tiếng Pháp" to "fr",
    "Tiếng Đức" to "de",
    "Tiếng Tây Ban Nha" to "es",
    "Tiếng Thái" to "th",
)
private const val NO_TRANSLATION = "Không dịch"
private val SOURCE_LANGUAGES = linkedMapOf<String, String?>("Tự động" to null).apply { putAll(LANGUAGES) }
private val TARGET_LANGUAGES = linkedMapOf<String, String?>(
    "Anh ⇄ Việt (hai chiều)" to TWO_WAY,
    NO_TRANSLATION to null,
).apply { putAll(LANGUAGES) }

class MainActivity : Activity() {
    private val main = Handler(Looper.getMainLooper())
    private lateinit var prefs: SharedPreferences
    private lateinit var status: TextView
    private lateinit var keyInput: EditText
    private lateinit var keyButton: Button
    private lateinit var mic: RadioButton
    private lateinit var system: RadioButton
    private lateinit var sourceLanguage: Spinner
    private lateinit var targetLanguage: Spinner
    private lateinit var startButton: Button
    private lateinit var clearButton: Button
    private lateinit var jumpButton: Button
    private lateinit var hint: TextView
    private lateinit var list: RecyclerView
    private val adapter = SegmentAdapter()

    private var refreshPending = false

    // Only a finger on the list turns following off, never the list's own movement
    private var following = true

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)
        prefs = getSharedPreferences("settings", MODE_PRIVATE)

        status = findViewById(R.id.status)
        keyInput = findViewById(R.id.key_input)
        keyButton = findViewById(R.id.key_button)
        mic = findViewById(R.id.source_mic)
        system = findViewById(R.id.source_system)
        sourceLanguage = findViewById(R.id.source_language)
        targetLanguage = findViewById(R.id.target_language)
        startButton = findViewById(R.id.start_button)
        clearButton = findViewById(R.id.clear_button)
        jumpButton = findViewById(R.id.jump_button)
        hint = findViewById(R.id.hint)
        list = findViewById(R.id.list)

        val root = findViewById<View>(R.id.root)
        root.setOnApplyWindowInsetsListener { view, insets ->
            @Suppress("DEPRECATION") // WindowInsets.Type needs Android 11
            view.setPadding(
                insets.systemWindowInsetLeft, insets.systemWindowInsetTop,
                insets.systemWindowInsetRight, insets.systemWindowInsetBottom,
            )
            insets
        }

        keyInput.setText(prefs.getString("key", ""))
        keyInput.visibility = if (keyInput.text.isEmpty()) View.VISIBLE else View.GONE
        keyButton.setOnClickListener {
            keyInput.visibility = if (keyInput.visibility == View.VISIBLE) View.GONE else View.VISIBLE
        }
        system.isChecked = prefs.getBoolean("system_audio", false)
        mic.isChecked = !system.isChecked

        setUpSpinner(sourceLanguage, SOURCE_LANGUAGES.keys.toList(), "source_language")
        setUpSpinner(targetLanguage, TARGET_LANGUAGES.keys.toList(), "target_language")

        startButton.setOnClickListener { toggle() }
        clearButton.setOnClickListener { Live.clear() }
        jumpButton.setOnClickListener {
            following = true
            scrollToEnd()
            refresh()
        }

        list.layoutManager = LinearLayoutManager(this)
        list.adapter = adapter
        list.itemAnimator = null // the live row changes many times a second
        list.addOnScrollListener(object : RecyclerView.OnScrollListener() {
            override fun onScrollStateChanged(recyclerView: RecyclerView, newState: Int) {
                if (newState == RecyclerView.SCROLL_STATE_DRAGGING) following = false
                if (newState == RecyclerView.SCROLL_STATE_IDLE && !recyclerView.canScrollVertically(1)) {
                    following = true
                }
                jumpButton.visibility = if (following) View.GONE else View.VISIBLE
            }
        })
    }

    private fun setUpSpinner(spinner: Spinner, options: List<String>, setting: String) {
        spinner.adapter = ArrayAdapter(this, R.layout.spinner_item, options).apply {
            setDropDownViewResource(R.layout.spinner_dropdown_item)
        }
        spinner.setSelection(prefs.getInt(setting, 0).coerceIn(options.indices))
        spinner.onItemSelectedListener = object : AdapterView.OnItemSelectedListener {
            override fun onItemSelected(parent: AdapterView<*>?, view: View?, position: Int, id: Long) {
                prefs.edit().putInt(setting, position).apply()
                refresh()
            }

            override fun onNothingSelected(parent: AdapterView<*>?) = Unit
        }
    }

    override fun onStart() {
        super.onStart()
        Live.onChange = ::scheduleRefresh
        refresh()
    }

    override fun onStop() {
        Live.onChange = null
        super.onStop()
    }

    private fun scheduleRefresh() {
        if (refreshPending) return
        refreshPending = true
        main.postDelayed({
            refreshPending = false
            refresh()
        }, REFRESH_MILLIS)
    }

    private fun refresh() {
        val running = Live.running
        status.text = Live.statusText
        startButton.text = if (running) "Dừng" else "Bắt đầu"
        startButton.isEnabled = !Live.stopping
        startButton.backgroundTintList = ColorStateList.valueOf(
            getColor(if (running) R.color.red else R.color.green),
        )
        val twoWay = targetLanguage.selectedItem == TARGET_LANGUAGES.keys.first()
        mic.isEnabled = !running
        system.isEnabled = !running
        targetLanguage.isEnabled = !running
        sourceLanguage.isEnabled = !running && !twoWay
        if (running) {
            window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        } else {
            window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        }

        adapter.sync()
        hint.visibility = if (adapter.itemCount == 0) View.VISIBLE else View.GONE
        jumpButton.visibility = if (following) View.GONE else View.VISIBLE
        if (following) scrollToEnd()
    }

    private fun scrollToEnd() {
        val last = adapter.itemCount - 1
        if (last < 0) return
        list.scrollToPosition(last)
        // A row taller than the screen needs a second step to reach its last line
        list.post { if (following) list.scrollBy(0, SCROLL_TO_END) }
    }

    private fun toggle() {
        if (Live.running) {
            TranslatorService.stop(this)
            return
        }
        val key = keyInput.text.toString().trim()
        if (key.isEmpty()) {
            Live.setStatus("Hãy nhập Soniox API key")
            keyInput.visibility = View.VISIBLE
            return
        }
        prefs.edit().putString("key", key).putBoolean("system_audio", system.isChecked).apply()
        keyInput.visibility = View.GONE

        val permissions = arrayListOf(Manifest.permission.RECORD_AUDIO)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            permissions += Manifest.permission.POST_NOTIFICATIONS
        }
        requestPermissions(permissions.toTypedArray(), REQUEST_PERMISSIONS)
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<String>, grantResults: IntArray) {
        if (requestCode != REQUEST_PERMISSIONS) return
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            Live.setStatus("App cần quyền ghi âm để hoạt động")
            return
        }
        if (mic.isChecked) begin(null) else askForProjection()
    }

    private fun askForProjection() {
        val manager = getSystemService(MediaProjectionManager::class.java)
        // Sharing a single app would capture no audio from the others
        val intent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            manager.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
        } else {
            manager.createScreenCaptureIntent()
        }
        startActivityForResult(intent, REQUEST_PROJECTION)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        if (requestCode != REQUEST_PROJECTION) return
        if (resultCode == RESULT_OK && data != null) {
            begin(data)
        } else {
            Live.setStatus("Chưa cho phép thu âm thanh máy")
        }
    }

    private fun begin(projection: Intent?) {
        val sourceLabel = sourceLanguage.selectedItem as String
        val targetLabel = targetLanguage.selectedItem as String
        val target = TARGET_LANGUAGES[targetLabel]
        val origin = if (projection != null) "Âm thanh máy" else "Micro"
        val languages = when {
            target == TWO_WAY -> targetLabel
            target == null -> "$sourceLabel, ${targetLabel.lowercase()}"
            else -> "$sourceLabel → ${targetLabel.lowercase()}"
        }
        Live.log = SessionLog(contentResolver, "$origin - $languages")
        Live.translating = target != null
        Live.running = true
        Live.current = Segment()
        following = true
        Live.setStatus("Đang kết nối...")
        val source = if (target == TWO_WAY) null else SOURCE_LANGUAGES[sourceLabel]
        TranslatorService.start(this, keyInput.text.toString().trim(), source, target, projection)
    }
}

/** Finished segments plus the one in progress. Only the changed rows are rebound. */
private class SegmentAdapter : RecyclerView.Adapter<SegmentAdapter.Holder>() {
    private var shown = 0

    class Holder(view: View) : RecyclerView.ViewHolder(view) {
        val time: TextView = view.findViewById(R.id.time)
        val original: TextView = view.findViewById(R.id.original)
        val translation: TextView = view.findViewById(R.id.translation)
    }

    private fun count() = Live.segments.size + if (Live.current.isEmpty) 0 else 1

    fun sync() {
        val count = count()
        when {
            count < shown -> notifyDataSetChanged()
            count > shown -> {
                if (shown > 0) notifyItemChanged(shown - 1)
                notifyItemRangeInserted(shown, count - shown)
            }
            count > 0 -> {
                notifyItemChanged(count - 1)
                if (count > 1) notifyItemChanged(count - 2)
            }
        }
        shown = count
    }

    override fun getItemCount() = shown

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = Holder(
        LayoutInflater.from(parent.context).inflate(R.layout.item_segment, parent, false),
    )

    override fun onBindViewHolder(holder: Holder, position: Int) {
        val segment = Live.segments.getOrNull(position) ?: Live.current
        val context = holder.itemView.context
        holder.time.text = segment.time

        val muted = context.getColor(R.color.muted)
        val faint = context.getColor(R.color.faint)
        val text = context.getColor(R.color.text)
        val accent = context.getColor(R.color.accent)

        if (segment.translating) {
            holder.original.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f)
            holder.original.text = styled(segment.original, segment.liveOriginal, muted, faint)
        } else {
            holder.original.setTextSize(TypedValue.COMPLEX_UNIT_SP, 20f)
            holder.original.text = styled(segment.original, segment.liveOriginal, text, accent)
        }
        val translated = styled(segment.translation, segment.liveTranslation, text, accent)
        holder.translation.text = translated
        holder.translation.visibility = if (translated.isEmpty()) View.GONE else View.VISIBLE
    }

    private fun styled(final: String, live: String, finalColor: Int, liveColor: Int): CharSequence {
        val whole = SpannableString((final + live).trimStart())
        val finalLength = final.trimStart().length.coerceAtMost(whole.length)
        whole.setSpan(ForegroundColorSpan(finalColor), 0, finalLength, Spannable.SPAN_EXCLUSIVE_EXCLUSIVE)
        whole.setSpan(ForegroundColorSpan(liveColor), finalLength, whole.length, Spannable.SPAN_EXCLUSIVE_EXCLUSIVE)
        return whole
    }
}
