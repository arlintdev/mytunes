# kotlinx.serialization keeps what it needs through its own consumer rules;
# the models only need their names kept for readable crash reports.
-keepattributes *Annotation*, InnerClasses
-keep,includedescriptorclasses class dev.notdone.mytunes.data.**$$serializer { *; }
-keepclassmembers class dev.notdone.mytunes.data.** {
    *** Companion;
}
